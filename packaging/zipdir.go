// zipdir —— 把目录打成 zip（发布打包用）。
//
// 为什么不用系统 zip / PowerShell Compress-Archive：
//   - zip 命令在 Windows 上通常不存在，Linux 上打包的结果又会随打包机不同；
//   - .NET / PowerShell 打出的 zip 不写 Unix 权限位（external attributes），
//     用户手动解压后 bin/nsoar 没有可执行位；
//   - 这里用 Go 标准库，显式设置 Unix 权限（bin/ 下 0755，其余 0644），
//     三个平台打出的 zip 完全一致。
//
// 用法:
//
//	go run packaging/zipdir.go -src <目录> -dst <zip 路径>
package main

import (
	"archive/zip"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	src := flag.String("src", "", "source directory")
	dst := flag.String("dst", "", "destination zip file")
	flag.Parse()
	if *src == "" || *dst == "" {
		fmt.Fprintln(os.Stderr, "用法: zipdir -src <目录> -dst <zip 路径>")
		os.Exit(2)
	}
	if err := zipDir(*src, *dst); err != nil {
		fmt.Fprintln(os.Stderr, "zipdir:", err)
		os.Exit(1)
	}
}

func zipDir(src, dst string) error {
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	zw := zip.NewWriter(out)
	root := filepath.Clean(src)
	err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)

		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.Modified = info.ModTime()
		mode := os.FileMode(0o644)
		if strings.HasPrefix(name, "bin/") {
			mode = 0o755
		}
		hdr.SetMode(mode)

		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, f)
		f.Close()
		return copyErr
	})
	if err != nil {
		zw.Close()
		return err
	}
	return zw.Close()
}
