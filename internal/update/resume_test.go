package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pkgBytes is a package whose every byte depends on its place, so a part
// joined at the wrong offset shows.
func pkgBytes(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	return b
}

// rangeLog records the Range header of every request.
type rangeLog struct {
	mu     sync.Mutex
	ranges []string
}

func (l *rangeLog) add(r *http.Request) {
	l.mu.Lock()
	l.ranges = append(l.ranges, r.Header.Get("Range"))
	l.mu.Unlock()
}

func (l *rangeLog) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.ranges...)
}

// serve answers like GitHub's file host: whole, or the asked range.
func serve(data []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}
}

// breakAfter sends n bytes from where the request asks, then drops the line.
func breakAfter(data []byte, n int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var start int
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &start); err == nil {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(data)-1, len(data)))
			w.Header().Set("Content-Length", fmt.Sprint(len(data)-start))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		}
		end := min(start+n, len(data))
		w.Write(data[start:end])
		w.(http.Flusher).Flush()
		time.Sleep(20 * time.Millisecond)
		panic(http.ErrAbortHandler)
	}
}

func resumeChecker(verify func(*Info, string) error) *Checker {
	c := NewChecker("windows", "1.0.0")
	c.Origin, c.Mirrors, c.verify = "", nil, verify
	return c
}

func sameAs(data []byte) func(*Info, string) error {
	return func(_ *Info, path string) error {
		if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
			return errors.New("bad package")
		}
		return nil
	}
}

// A line that drops after some bytes is continued at once from where it
// stopped, not started over.
func TestDownloadContinuesBrokenLine(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	var first atomic.Bool
	first.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		if first.Swap(false) {
			breakAfter(data, 1500)(w, r)
			return
		}
		serve(data)(w, r)
	}))
	defer srv.Close()
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	path, err := resumeChecker(sameAs(data)).Download(context.Background(), info, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
		t.Fatal("package differs")
	}
	got := log.get()
	if len(got) != 2 || got[0] != "" || got[1] == "" || got[1] == "bytes=0-" {
		t.Fatalf("requests %q", got)
	}
}

// What an earlier try left is continued by the next one; a part of another
// version is dropped.
func TestDownloadContinuesEarlierTry(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		serve(data)(w, r)
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "p.zip.part"), data[:1200], 0o600)
	old := filepath.Join(dir, "old.zip.part")
	os.WriteFile(old, []byte("old"), 0o600)
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	path, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
		t.Fatal("package differs")
	}
	if got := log.get(); len(got) != 1 || got[0] != "bytes=1200-" {
		t.Fatalf("requests %q", got)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("part of another version kept")
	}
}

// Every try that breaks keeps what it got; the next try finishes the rest.
func TestDownloadKeepsPartAcrossFailedTries(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	var broken atomic.Bool
	broken.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		if broken.Load() {
			breakAfter(data, 300)(w, r)
			return
		}
		serve(data)(w, r)
	}))
	defer srv.Close()
	dir := t.TempDir()
	c := resumeChecker(sameAs(data))
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	if _, err := c.Download(context.Background(), info, dir, nil); err == nil {
		t.Fatal("a line that always drops must fail")
	}
	st, err := os.Stat(filepath.Join(dir, "p.zip.part"))
	if err != nil || st.Size() != 300*(maxResumes+1) {
		t.Fatalf("part %v %v", st, err)
	}
	broken.Store(false)
	path, err := c.Download(context.Background(), info, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
		t.Fatal("package differs")
	}
	got := log.get()
	if last := got[len(got)-1]; last != fmt.Sprintf("bytes=%d-", 300*(maxResumes+1)) {
		t.Fatalf("last request %q", last)
	}
}

// A server that does not continue downloads sends the package whole, and
// that replaces the part.
func TestDownloadWholeWhenRangeIgnored(t *testing.T) {
	data := pkgBytes(4000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "p.zip.part"), []byte("stale part"), 0o600)
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	path, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
		t.Fatal("package differs")
	}
}

// A refused or mismatched range starts the package over.
func TestDownloadStartsOverOnBadRange(t *testing.T) {
	data := pkgBytes(4000)
	for name, bad := range map[string]http.HandlerFunc{
		"416": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusRequestedRangeNotSatisfiable) },
		"wrong start": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
			w.WriteHeader(http.StatusPartialContent)
			w.Write(data)
		},
		"other size": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Range", "bytes 1200-9999/10000")
			w.WriteHeader(http.StatusPartialContent)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var log rangeLog
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				log.add(r)
				if r.Header.Get("Range") != "" {
					bad(w, r)
					return
				}
				w.Write(data)
			}))
			defer srv.Close()
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "p.zip.part"), data[:1200], 0o600)
			info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
			path, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
				t.Fatal("package differs")
			}
			if got := log.get(); len(got) != 2 || got[0] != "bytes=1200-" || got[1] != "" {
				t.Fatalf("requests %q", got)
			}
		})
	}
}

// A continued package that fails verification may owe it to the part from
// before: the same route fetches it once more, whole.
func TestDownloadRefetchesWholeWhenContinuedPackageFails(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		serve(data)(w, r)
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "p.zip.part"), bytes.Repeat([]byte{'x'}, 1200), 0o600) // not this package's bytes
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	path, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
		t.Fatal("package differs")
	}
	if got := log.get(); len(got) != 2 || got[0] != "bytes=1200-" || got[1] != "" {
		t.Fatalf("requests %q", got)
	}
}

// A part as long as the package (or longer) is not a part of it.
func TestDownloadDropsPartNotShorterThanPackage(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		serve(data)(w, r)
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "p.zip.part"), make([]byte, 5000), 0o600)
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil); err != nil {
		t.Fatal(err)
	}
	if got := log.get(); len(got) != 1 || got[0] != "" {
		t.Fatalf("requests %q", got)
	}
}

func TestContentRange(t *testing.T) {
	for v, want := range map[string][4]int64{
		"bytes 100-199/200": {100, 199, 200, 1},
		"bytes 100-149/200": {100, 149, 200, 1},
		"bytes 100-199/*":   {100, 199, -1, 1},
		"bytes 100-99/200":  {0, 0, 0, 0},
		"bytes 100-200/200": {0, 0, 0, 0},
		"":                  {0, 0, 0, 0},
	} {
		s, e, total, ok := contentRange(v)
		if s != want[0] || e != want[1] || total != want[2] || ok != (want[3] == 1) {
			t.Errorf("%q: %d %d %d %v", v, s, e, total, ok)
		}
	}
}

// A route that ignores Range and drops at the same place every time gets
// no further, so it is not fetched whole again and again.
func TestDownloadNoRepeatsWhenRouteNeverGetsFurther(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Write(data[:300]) // whole every time, Range or not
		w.(http.Flusher).Flush()
		time.Sleep(20 * time.Millisecond)
		panic(http.ErrAbortHandler)
	}))
	defer srv.Close()
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, t.TempDir(), nil); err == nil {
		t.Fatal("a route that always drops must fail")
	}
	// The first try got 300 bytes; the second, sent whole again, got no
	// further: no more tries.
	if got := log.get(); len(got) != 2 {
		t.Fatalf("requests %q", got)
	}
}

// A proxy that sends a file in ranges of its own size is followed range by
// range to the end, keeping every piece.
func TestDownloadFollowsShortRanges(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		var start int
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &start); err != nil {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data[:500]) // the first answer breaks
			w.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
			panic(http.ErrAbortHandler)
		}
		end := min(start+1000, len(data)) - 1
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
		w.Header().Set("Content-Length", fmt.Sprint(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[start : end+1])
	}))
	defer srv.Close()
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	path, err := resumeChecker(sameAs(data)).Download(context.Background(), info, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
		t.Fatal("package differs")
	}
	want := []string{"", "bytes=500-", "bytes=1500-", "bytes=2500-", "bytes=3500-"}
	if got := log.get(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests %q", got)
	}
}

// A part that must go (not shorter than the package) but cannot be removed
// ends the try before asking for anything, instead of being asked for again.
func TestDownloadStopsWhenPartCannotBeRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a read-only folder does not stop removing files on Windows")
	}
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		w.Write(data)
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "p.zip.part"), pkgBytes(5000), 0o600)
	probe := filepath.Join(dir, "probe")
	os.WriteFile(probe, nil, 0o600)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Skip(err)
	}
	defer os.Chmod(dir, 0o700)
	if os.Remove(probe) == nil {
		t.Skip("this account removes files in a read-only folder (root)")
	}
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil); err == nil || !strings.Contains(err.Error(), "删不掉") {
		t.Fatalf("err %v", err)
	}
	if got := log.get(); len(got) != 0 {
		t.Fatalf("requests %q", got)
	}
}

// A route that turns every request down with 416 is asked once with the
// range and once whole, then left: the fallback does not loop.
func TestDownloadRefusingRouteAskedTwice(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	defer srv.Close()
	dir := t.TempDir()
	part := filepath.Join(dir, "p.zip.part")
	os.WriteFile(part, data[:1200], 0o600)
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil); err == nil || !strings.Contains(err.Error(), "416") {
		t.Fatalf("err %v", err)
	}
	want := []string{"bytes=1200-", ""}
	if got := log.get(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests %q", got)
	}
	if b, _ := os.ReadFile(part); !bytes.Equal(b, data[:1200]) {
		t.Fatalf("part is %d bytes", len(b))
	}
}

// Brackets in the cache folder's path are not a pattern.
func TestDropOtherPartsTakesPathLiterally(t *testing.T) {
	root := t.TempDir()
	dir, look := filepath.Join(root, "user[1]"), filepath.Join(root, "user1")
	os.MkdirAll(dir, 0o700)
	os.MkdirAll(look, 0o700)
	other := filepath.Join(look, "x.zip.part")
	os.WriteFile(other, nil, 0o600)
	stale, keep := filepath.Join(dir, "old.zip.part"), filepath.Join(dir, "new.zip.part")
	os.WriteFile(stale, nil, 0o600)
	os.WriteFile(keep, nil, 0o600)
	dropOtherParts(dir, keep)
	if _, err := os.Stat(other); err != nil {
		t.Fatal("removed a part in another folder")
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale part kept")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("removed the part being fetched")
	}
}

// A route that sends the package whole over a longer part from before, and
// drops early, leaves that part as it was; one that gets further replaces it.
func TestDownloadWholeAnswerKeepsLongerPart(t *testing.T) {
	data := pkgBytes(4000)
	for _, tc := range []struct {
		name     string
		dropAt   int
		wantPart int
	}{{"drops before the part's end", 1000, 3000}, {"gets further", 3500, 3500}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				w.Write(data[:tc.dropAt]) // whole, Range or not
				w.(http.Flusher).Flush()
				time.Sleep(20 * time.Millisecond)
				panic(http.ErrAbortHandler)
			}))
			defer srv.Close()
			dir := t.TempDir()
			part := filepath.Join(dir, "p.zip.part")
			os.WriteFile(part, data[:3000], 0o600)
			info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
			if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil); err == nil {
				t.Fatal("a route that always drops must fail")
			}
			b, err := os.ReadFile(part)
			if err != nil || !bytes.Equal(b, data[:tc.wantPart]) {
				t.Fatalf("part is %d bytes, want %d (%v)", len(b), tc.wantPart, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "p.zip.whole.part")); !os.IsNotExist(err) {
				t.Fatal("whole answer's file left behind")
			}
		})
	}
}

// A proxy handing out tiny pieces gets maxRanges of them, then the next route
// takes over from what came.
func TestDownloadBoundsTinyRanges(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		var start int
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &start)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start, len(data)))
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[start : start+1])
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "p.zip.part"), data[:100], 0o600)
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil); err == nil || !strings.Contains(err.Error(), "一小段") {
		t.Fatalf("err %v", err)
	}
	if n := len(log.get()); n != maxRanges {
		t.Fatalf("%d requests, want %d", n, maxRanges)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "p.zip.part")); !bytes.Equal(b, data[:100+maxRanges]) {
		t.Fatalf("part is %d bytes", len(b))
	}
}

// A whole answer too large to be the package is turned down before anything
// is written: the part from before stays as it was.
func TestDownloadOversizeAnswerKeepsPart(t *testing.T) {
	data := pkgBytes(4000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(maxPackageBytes+1))
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	defer srv.Close()
	dir := t.TempDir()
	part := filepath.Join(dir, "p.zip.part")
	os.WriteFile(part, data[:3000], 0o600)
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil); err == nil || !strings.Contains(err.Error(), "过大") {
		t.Fatalf("err %v", err)
	}
	if b, _ := os.ReadFile(part); !bytes.Equal(b, data[:3000]) {
		t.Fatalf("part is %d bytes", len(b))
	}
}

// Without a size in the metadata, the range answer's total is the size: an
// answer that ends short of its range is continued, not taken for the package.
func TestDownloadShortRangeWithoutKnownSize(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		var start int
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &start)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(data)-1, len(data)))
		if start == 1200 {
			// No Content-Length: the body just ends early, without an error.
			w.WriteHeader(http.StatusPartialContent)
			w.Write(data[start : start+1000])
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(data)-start))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[start:])
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "p.zip.part"), data[:1200], 0o600)
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip"}
	path, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
		t.Fatal("package differs")
	}
	want := []string{"bytes=1200-", "bytes=2200-"}
	if got := log.get(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests %q", got)
	}
}

// A route that refuses to continue (416, or a range of something else) and
// drops the whole package at the same place every time gets no further than
// the part it made drop, so it is not tried again and again.
func TestDownloadNoRepeatsWhenRouteCannotContinue(t *testing.T) {
	data := pkgBytes(4000)
	for _, tc := range []struct {
		name   string
		answer func(w http.ResponseWriter)
	}{
		{"416", func(w http.ResponseWriter) { w.WriteHeader(http.StatusRequestedRangeNotSatisfiable) }},
		{"wrong start", func(w http.ResponseWriter) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
			w.WriteHeader(http.StatusPartialContent)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log rangeLog
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				log.add(r)
				if r.Header.Get("Range") != "" {
					tc.answer(w)
					return
				}
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				w.Write(data[:300])
				w.(http.Flusher).Flush()
				time.Sleep(20 * time.Millisecond)
				panic(http.ErrAbortHandler)
			}))
			defer srv.Close()
			dir := t.TempDir()
			part := filepath.Join(dir, "p.zip.part")
			os.WriteFile(part, data[:1200], 0o600)
			info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
			if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil); err == nil {
				t.Fatal("a route that always drops must fail")
			}
			want := []string{"bytes=1200-", ""}
			if got := log.get(); strings.Join(got, "|") != strings.Join(want, "|") {
				t.Fatalf("requests %q", got)
			}
			// The whole download got only 300 bytes: the longer part stays.
			if b, _ := os.ReadFile(part); !bytes.Equal(b, data[:1200]) {
				t.Fatalf("part is %d bytes", len(b))
			}
		})
	}
}

// A range answer that sends more than the range it named, then breaks, is
// not continued from past that range: the part goes.
func TestDownloadRangeOverrunDropsPart(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 1200-2199/%d", len(data)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[1200:2700]) // 1500 bytes for a 1000-byte range
		w.(http.Flusher).Flush()
		time.Sleep(20 * time.Millisecond)
		panic(http.ErrAbortHandler)
	}))
	defer srv.Close()
	dir := t.TempDir()
	part := filepath.Join(dir, "p.zip.part")
	os.WriteFile(part, data[:1200], 0o600)
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
	if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil); err == nil || !strings.Contains(err.Error(), errSizeMismatch.Error()) {
		t.Fatalf("err %v", err)
	}
	if got := log.get(); len(got) != 1 {
		t.Fatalf("requests %q", got)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal("part past the named range kept")
	}
}

// A range whose answer gives no total ("*") and no size in the metadata says
// nothing about where the package ends: it is fetched whole, not taken as done.
func TestDownloadRangeOfUnknownTotal(t *testing.T) {
	data := pkgBytes(4000)
	var log rangeLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		if r.Header.Get("Range") == "" {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data)
			return
		}
		w.Header().Set("Content-Range", "bytes 1200-2199/*")
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[1200:2200])
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "p.zip.part"), data[:1200], 0o600)
	info := &Info{name: "p.zip", url: srv.URL + "/p.zip"}
	// The short file is never handed over as the package.
	checks := 0
	verify := func(i *Info, path string) error {
		checks++
		return sameAs(data)(i, path)
	}
	path, err := resumeChecker(verify).Download(context.Background(), info, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if checks != 1 {
		t.Fatalf("verified %d times", checks)
	}
	if _, err := os.Stat(filepath.Join(dir, "p.zip.part")); !os.IsNotExist(err) {
		t.Fatal("part left after the package passed")
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
		t.Fatal("package differs")
	}
	want := []string{"bytes=1200-", ""}
	if got := log.get(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests %q", got)
	}
}

// A route that will not continue the part and sends a whole package that
// fails verification costs only that package: the part from before stays for
// the next route, and the route is not asked for it whole once more.
func TestDownloadBadWholeKeepsPart(t *testing.T) {
	data := pkgBytes(4000)
	bad := bytes.Repeat([]byte{'x'}, len(data))
	for _, tc := range []struct {
		name     string
		requests []string
		part     int
	}{
		// 416 at once: the whole answer is the only download.
		{"refused at once", []string{"bytes=1200-", ""}, 1200},
		// A range first, then 416: the package no longer holds what came
		// before this route, so it is not fetched whole again.
		{"refused after a range", []string{"bytes=1200-", "bytes=2200-", ""}, 2200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log rangeLog
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				log.add(r)
				switch rg := r.Header.Get("Range"); {
				case rg == "":
					w.Header().Set("Content-Length", fmt.Sprint(len(bad)))
					w.Write(bad)
				case rg == "bytes=1200-" && tc.part == 2200:
					w.Header().Set("Content-Range", fmt.Sprintf("bytes 1200-2199/%d", len(data)))
					w.Header().Set("Content-Length", "1000")
					w.WriteHeader(http.StatusPartialContent)
					w.Write(data[1200:2200])
				default:
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				}
			}))
			defer srv.Close()
			dir := t.TempDir()
			part := filepath.Join(dir, "p.zip.part")
			os.WriteFile(part, data[:1200], 0o600)
			info := &Info{name: "p.zip", url: srv.URL + "/p.zip", wantSize: int64(len(data))}
			if _, err := resumeChecker(sameAs(data)).Download(context.Background(), info, dir, nil); err == nil {
				t.Fatal("a bad package passed")
			}
			if got := log.get(); strings.Join(got, "|") != strings.Join(tc.requests, "|") {
				t.Fatalf("requests %q", got)
			}
			if b, _ := os.ReadFile(part); !bytes.Equal(b, data[:tc.part]) {
				t.Fatalf("part is %d bytes", len(b))
			}
		})
	}
}
