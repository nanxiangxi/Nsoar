package toolchain

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ExtractZip 把 zip 解压到 dst（防 zip-slip：条目路径不得逃出 dst）。
func ExtractZip(zipPath, dst string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	cleanDst := filepath.Clean(dst)
	for _, f := range r.File {
		name := filepath.Clean(filepath.FromSlash(f.Name))
		if name == "." {
			continue
		}
		if filepath.IsAbs(name) || strings.HasPrefix(name, ".."+string(filepath.Separator)) || name == ".." {
			return fmt.Errorf("压缩包条目路径非法: %s", f.Name)
		}
		target := filepath.Join(cleanDst, name)
		if !strings.HasPrefix(filepath.Clean(target), cleanDst+string(filepath.Separator)) &&
			filepath.Clean(target) != cleanDst {
			return fmt.Errorf("压缩包条目逃逸目标目录: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := extractZipFile(f, target); err != nil {
			return err
		}
	}
	return nil
}

func extractZipFile(f *zip.File, target string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// FindToolchainRoot 在 dir 下（含子目录，最多 4 层）查找工具链根：
// 含 bin/clang[.exe] 且（有随附系统根或 clang 本身）的目录。
// 用于「解压后自动定位」——发行包通常带一层顶层目录。
func FindToolchainRoot(dir string) string {
	if dir == "" {
		return ""
	}
	if _, _, ok := clangInRoot(dir); ok {
		return dir
	}
	var found string
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || found != "" {
			return nil
		}
		if !info.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		d := 0
		if rel != "." {
			d = strings.Count(rel, string(filepath.Separator)) + 1
		}
		if d > 4 {
			return filepath.SkipDir
		}
		if d == 0 {
			return nil
		}
		if _, _, ok := clangInRoot(path); ok {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// IsArchive 判断路径是否是我们支持的压缩包（当前支持 .zip）。
func IsArchive(p string) bool {
	return strings.EqualFold(filepath.Ext(p), ".zip")
}
