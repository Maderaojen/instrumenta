package usb

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BackupDir is where backups go, one folder per run.
func BackupDir(home, label string, now time.Time) string {
	name := sanitize(label)
	if name == "" {
		name = "usb"
	}
	return filepath.Join(home, "instrumenta-backups", name+"-"+now.Format("20060102-150405"))
}

// BackupProgress is reported while copying.
type BackupProgress struct {
	Bytes, Files int64
	Current      string
}

// BackupResult sums up a backup.
type BackupResult struct {
	Bytes, Files int64
	Failed       []string // paths that could not be copied, with the reason
}

// macJunk are files macOS leaves on drives; they are not worth backing up.
func macJunk(name string) bool {
	return strings.HasPrefix(name, "._") || name == ".Spotlight-V100" || name == ".Trashes" || name == ".fseventsd" || name == ".DS_Store"
}

// isTopLostFound is ext4's lost+found at the top of the drive: fsck's, not
// the user's, and usually unreadable.
func isTopLostFound(src, p string, d fs.DirEntry) bool {
	return d.IsDir() && d.Name() == "lost+found" && filepath.Dir(p) == filepath.Clean(src)
}

// Measure walks src and returns the bytes and files a backup would copy.
func Measure(ctx context.Context, src string) (bytes, files int64, err error) {
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if p != src && (macJunk(d.Name()) || isTopLostFound(src, p, d)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				bytes += fi.Size()
				files++
			}
		}
		return nil
	})
	return
}

// Backup copies the readable contents of src into dst, keeping
// modification times. Unreadable files are listed rather than stopping the
// copy; macOS metadata files are skipped.
func Backup(ctx context.Context, src, dst string, report func(BackupProgress)) (BackupResult, error) {
	var r BackupResult
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return r, err
	}
	buf := make([]byte, 1<<20)
	last := time.Time{}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(src, p)
		if err != nil {
			r.Failed = append(r.Failed, fmt.Sprintf("%s：%v", rel, err))
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == "." {
			return nil
		}
		if macJunk(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if isTopLostFound(src, p, d) {
			return filepath.SkipDir
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				r.Failed = append(r.Failed, fmt.Sprintf("%s：%v", rel, err))
				return filepath.SkipDir
			}
		case d.Type()&fs.ModeSymlink != 0:
			if link, err := os.Readlink(p); err == nil {
				_ = os.Symlink(link, target)
			}
		case d.Type().IsRegular():
			n, err := copyFile(ctx, p, target, buf, func(n int64) {
				if time.Since(last) > 100*time.Millisecond {
					last = time.Now()
					report(BackupProgress{Bytes: r.Bytes + n, Files: r.Files, Current: rel})
				}
			})
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				r.Failed = append(r.Failed, fmt.Sprintf("%s：%v", rel, err))
				return nil
			}
			r.Bytes += n
			r.Files++
		}
		return nil
	})
	report(BackupProgress{Bytes: r.Bytes, Files: r.Files})
	return r, err
}

func copyFile(ctx context.Context, src, dst string, buf []byte, progress func(int64)) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return 0, err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	var n int64
	for {
		if ctx.Err() != nil {
			out.Close()
			os.Remove(dst)
			return n, ctx.Err()
		}
		k, rerr := in.Read(buf)
		if k > 0 {
			if _, werr := out.Write(buf[:k]); werr != nil {
				out.Close()
				return n, werr
			}
			n += int64(k)
			progress(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return n, rerr
		}
	}
	if err := out.Close(); err != nil {
		return n, err
	}
	_ = os.Chtimes(dst, fi.ModTime(), fi.ModTime())
	return n, nil
}
