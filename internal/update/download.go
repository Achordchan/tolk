package update

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	maxPackageBytes    = 400 << 20
	maxZipMembers      = 20000
	maxZipUncompressed = 800 << 20
	maxZipRatio        = 100.0
)

// Download fetches the package into dir and returns its path. It tests every
// route (github.com and the mirrors) first and downloads over the fastest,
// moving on to the next when one breaks or its package fails verification.
// What a broken download got is kept and continued, by the next route or by
// the next try (#73): on a slow line that drops after minutes, starting over
// each time may never get to the end.
func (c *Checker) Download(ctx context.Context, info *Info, dir string, progress func(done, total int64)) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, filepath.Base(info.name))
	dropOtherParts(dir, dest+partSuffix)
	var errs []string
	reloaded := false
	for _, u := range c.rank(ctx, c.routes(info.url)) {
		name := routeName(u, c.Origin)
		c.logf("从 %s 下载 %s", name, info.name)
		path, continued, err := c.routeDownload(ctx, u, name, dest, info.wantSize, progress)
		if errors.Is(err, errSizeMismatch) && !reloaded && info.reload != nil {
			// The size may be what is wrong (a mirror's metadata): ask
			// GitHub once and try this route again if that differs.
			reloaded = true
			if info.reload(ctx) {
				path, continued, err = c.routeDownload(ctx, u, name, dest, info.wantSize, progress)
			}
		}
		if err == nil && c.verify != nil {
			// A route that hands back a damaged package is skipped like
			// one that breaks, so the next route still gets its turn.
			err = c.verify(info, path)
			if err != nil && !reloaded && info.reload != nil {
				// Once: the signature may be what is wrong (a mirror's
				// metadata), not the package.
				reloaded = true
				if info.reload(ctx) {
					err = c.verify(info, path)
				}
			}
			if err != nil {
				os.Remove(path)
			}
			if err != nil && continued && ctx.Err() == nil {
				// The part that came before (another route, an earlier
				// try) may be what is damaged: this route once more, whole.
				c.logf("续传的 %s 没通过校验，从 %s 重新完整下载", info.name, name)
				path, _, err = c.routeDownload(ctx, u, name, dest, info.wantSize, progress)
				if err == nil {
					if err = c.verify(info, path); err != nil {
						os.Remove(path)
					}
				}
			}
		}
		if err == nil {
			return path, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		errs = append(errs, fmt.Sprintf("%s：%v", name, err))
	}
	return "", fmt.Errorf("下载更新包失败：%s", strings.Join(errs, "；"))
}

// partSuffix marks a download in progress; it is kept when the download breaks.
const partSuffix = ".part"

// maxResumes bounds how often one route is continued at once after breaking.
const maxResumes = 5

// routeDownload fetches over one route. A route that breaks after delivering
// something is continued at once, up to maxResumes times; one that breaks
// before is left for the next route. continued says whether the result
// started from bytes that were there before this route began.
func (c *Checker) routeDownload(ctx context.Context, u, name, dest string, want int64, progress func(done, total int64)) (path string, continued bool, err error) {
	for tries := 0; ; tries++ {
		r, err := c.fetchTo(ctx, u, dest, want, true, progress)
		if tries == 0 {
			continued = r.resumed
		}
		if err != nil && r.progressed && tries < maxResumes && ctx.Err() == nil {
			c.logf("%s 下载中断（%v），已下载的部分接着下", name, err)
			continue
		}
		return r.path, continued, err
	}
}

// dropOtherParts removes unfinished downloads in dir other than keep: those
// of a version that is no longer the one being fetched.
func dropOtherParts(dir, keep string) {
	parts, _ := filepath.Glob(filepath.Join(dir, "*"+partSuffix))
	for _, p := range parts {
		if p != keep {
			os.Remove(p)
		}
	}
}

// errSizeMismatch is a package of another size than the metadata says.
var errSizeMismatch = errors.New("更新包大小与发布信息不一致")

// fetchResult is what one fetchTo attempt did: the finished file, whether it
// continued a part left before, and whether it added bytes to the part.
type fetchResult struct {
	path       string
	resumed    bool
	progressed bool
}

// fetchTo downloads url to dest. With resume, a part an earlier attempt left
// is continued with a Range request, and a broken download keeps its part;
// the package is still verified whole afterwards, so a part from another
// route can only cost a download, never pass as the package.
func (c *Checker) fetchTo(ctx context.Context, url, dest string, want int64, resume bool, progress func(done, total int64)) (fetchResult, error) {
	tmp := dest + partSuffix
	var have int64
	if resume {
		if st, err := os.Stat(tmp); err == nil && st.Mode().IsRegular() {
			have = st.Size()
		}
		if want > 0 && have >= want {
			os.Remove(tmp) // as long as or longer than the package: not a part of it
			have = 0
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fetchResult{}, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	client := *c.Client
	client.Timeout = 0 // the context bounds the download, not a fixed clock
	resp, err := client.Do(req)
	if err != nil {
		return fetchResult{}, err
	}
	defer resp.Body.Close()
	res := fetchResult{}
	switch {
	case have > 0 && resp.StatusCode == http.StatusPartialContent:
		start, total, ok := contentRange(resp.Header.Get("Content-Range"))
		if !ok || start != have || (want > 0 && total >= 0 && total != want) {
			// Not the rest of this package: start it over.
			resp.Body.Close()
			os.Remove(tmp)
			return c.fetchTo(ctx, url, dest, want, resume, progress)
		}
		res.resumed = true
	case have > 0 && resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		resp.Body.Close()
		os.Remove(tmp)
		return c.fetchTo(ctx, url, dest, want, resume, progress)
	case resp.StatusCode == http.StatusOK:
		have = 0 // sent whole: the server does not continue downloads
	default:
		return fetchResult{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	total := resp.ContentLength
	if total >= 0 {
		total += have
	}
	if total > maxPackageBytes || want > maxPackageBytes {
		os.Remove(tmp)
		return fetchResult{}, errors.New("更新包体积过大")
	}
	if want > 0 {
		total = want
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if have > 0 {
		flags = os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(tmp, flags, 0o600)
	if err != nil {
		return fetchResult{}, err
	}
	done := have
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			done += int64(n)
			if done > maxPackageBytes || (want > 0 && done > want) {
				f.Close()
				os.Remove(tmp)
				if done > maxPackageBytes {
					return fetchResult{}, errors.New("更新包体积过大")
				}
				return fetchResult{}, errSizeMismatch
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				os.Remove(tmp)
				return fetchResult{}, werr
			}
			res.progressed = true
			if progress != nil {
				progress(done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			if !resume {
				os.Remove(tmp)
			}
			return res, rerr
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fetchResult{}, err
	}
	if want > 0 && done != want {
		os.Remove(tmp)
		return fetchResult{}, errSizeMismatch
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return fetchResult{}, err
	}
	res.path = dest
	return res, nil
}

// contentRange reads "bytes start-end/total"; total is -1 when given as "*".
func contentRange(v string) (start, total int64, ok bool) {
	spec, found := strings.CutPrefix(v, "bytes ")
	if !found {
		return 0, 0, false
	}
	span, size, found := strings.Cut(spec, "/")
	from, to, found2 := strings.Cut(span, "-")
	if !found || !found2 {
		return 0, 0, false
	}
	start, err1 := strconv.ParseInt(from, 10, 64)
	end, err2 := strconv.ParseInt(to, 10, 64)
	if err1 != nil || err2 != nil || start < 0 || start > end {
		return 0, 0, false
	}
	if size == "*" {
		return start, -1, true
	}
	total, err := strconv.ParseInt(size, 10, 64)
	if err != nil || end >= total {
		return 0, 0, false
	}
	return start, total, true
}

// Verify checks the downloaded package against the embedded public keys.
func Verify(info *Info, path string) error {
	sum, size, err := SHA256File(path)
	if err != nil {
		return err
	}
	if info.wantSize > 0 && size != info.wantSize {
		return errors.New("更新包大小与发布信息不一致，已终止更新")
	}
	if info.sig == "" {
		return errors.New("更新包缺少有效签名，已终止更新")
	}
	switch info.pkgGOOS {
	case "windows":
		if info.sha != "" && sum != info.sha {
			return errors.New("更新包校验值与发布信息不一致，已终止更新")
		}
		return VerifyPayload(windowsKey, Payload{
			AppVersion: info.Version, Filename: info.name, PackageType: "windows_full_update",
			Platform: "windows", SHA256: sum, SizeBytes: size,
		}, info.sig)
	case "darwin":
		return VerifyFileBytes(sparkleKey, path, info.sig)
	}
	return errors.New("这个系统暂不支持自动更新")
}

// ExtractZip unpacks a zip into dest, refusing path escapes, zip bombs and
// anything but plain files and directories.
func ExtractZip(zipPath, dest string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return errors.New("更新包不是有效的 zip 文件")
	}
	defer zr.Close()
	if len(zr.File) > maxZipMembers {
		return fmt.Errorf("更新包文件数过多：%d", len(zr.File))
	}
	root, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	var total uint64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		total += f.UncompressedSize64
		if total > maxZipUncompressed {
			return errors.New("更新包解压后体积过大")
		}
		if f.CompressedSize64 > 0 && f.UncompressedSize64 > 1<<20 &&
			float64(f.UncompressedSize64)/float64(f.CompressedSize64) > maxZipRatio {
			return errors.New("更新包压缩比异常")
		}
	}
	for _, f := range zr.File {
		target := filepath.Join(root, filepath.FromSlash(f.Name))
		if target != root && !strings.HasPrefix(target, root+string(os.PathSeparator)) {
			return errors.New("更新包包含非法路径")
		}
		mode := f.FileInfo().Mode()
		switch {
		case f.FileInfo().IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case mode&os.ModeSymlink != 0:
			return errors.New("更新包包含符号链接")
		case mode.IsRegular():
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := writeZipFile(f, target, mode.Perm()|0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeZipFile(f *zip.File, target string, perm os.FileMode) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(rc, int64(f.UncompressedSize64)+1)); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
