package mod

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"Nsoar/module"
)

// 远程依赖（当前支持 GitHub 仓库根）。
//
//   nsoar mod add github.com/user/repo@1.2.3
//
// 下载 https://codeload.github.com/user/repo/zip/refs/tags/v1.2.3，
// 解压到 <项目>/pkg/deps/github.com/user/repo/1.2.3/。
// latest 通过 GitHub tags API 选择最高 semver；无 tag 时回退 main 分支（0.0.0）。

const maxZipBytes = 64 << 20

type githubRepo struct {
	Owner string
	Name  string
}

func parseGitHubPath(importPath string) (githubRepo, bool) {
	parts := strings.Split(importPath, "/")
	if len(parts) != 3 || parts[0] != "github.com" || parts[1] == "" || parts[2] == "" {
		return githubRepo{}, false
	}
	return githubRepo{Owner: parts[1], Name: parts[2]}, true
}

func isRemoteDependency(importPath string) bool {
	_, ok := parseGitHubPath(importPath)
	return ok
}

// fetchDependency 下载并展开远程依赖。返回选中的版本（如 "1.2.3"）。
func fetchDependency(projectRoot, importPath, constraintText string) (string, error) {
	repo, ok := parseGitHubPath(importPath)
	if !ok {
		return "", fmt.Errorf("暂不支持远程依赖 '%s'（仅支持 github.com/owner/repo）", importPath)
	}
	version, ref, err := resolveGitHubRef(repo, constraintText)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(projectRoot, "pkg", "deps", filepath.FromSlash(importPath), version)
	if _, err := os.Stat(dest); err == nil {
		return version, nil // 已下载
	}
	zipURL := fmt.Sprintf("https://codeload.github.com/%s/%s/zip/refs/%s/%s", repo.Owner, repo.Name, refKind(ref), ref)
	if err := downloadZip(zipURL, dest); err != nil {
		// 无 tag 时默认分支可能是 main 或 master；依次回退。
		if ref == "main" {
			zipURL = fmt.Sprintf("https://codeload.github.com/%s/%s/zip/refs/heads/master", repo.Owner, repo.Name)
			if err2 := downloadZip(zipURL, dest); err2 != nil {
				return "", err
			}
			return version, nil
		}
		return "", err
	}
	return version, nil
}

func refKind(ref string) string {
	// 版本 tag 用 tags；main/master 回退用 heads。
	if strings.HasPrefix(ref, "v") || ref[0] >= '0' && ref[0] <= '9' {
		return "tags"
	}
	return "heads"
}

// resolveGitHubRef 把约束转换为 (版本, git ref)。
func resolveGitHubRef(repo githubRepo, constraintText string) (string, string, error) {
	text := strings.TrimSpace(constraintText)
	if text == "" || text == "latest" || text == "*" {
		if v, err := latestGitHubTag(repo); err == nil && v != "" {
			return v, "v" + v, nil
		}
		return "0.0.0", "main", nil
	}
	c, err := module.ParseConstraint(text)
	if err != nil {
		return "", "", fmt.Errorf("版本约束非法: %v", err)
	}
	base := strings.TrimPrefix(strings.TrimPrefix(c.Raw, "^"), "~")
	base = strings.TrimPrefix(base, "v")
	if base == "" || base == "latest" {
		return "0.0.0", "main", nil
	}
	if _, err := strconv.Atoi(strings.Split(base, ".")[0]); err != nil {
		return "", "", fmt.Errorf("远程依赖版本必须是数字 semver（得到 %q）", c.Raw)
	}
	return base, "v" + base, nil
}

func latestGitHubTag(repo githubRepo) (string, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	url := fmt.Sprintf("https://api.github.com/repos/%s/%s/tags?per_page=100", repo.Owner, repo.Name)
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "nsoar-mod")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("GitHub tags API 返回 %s", resp.Status)
	}
	var tags []struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tags); err != nil {
		return "", err
	}
	best := ""
	for _, t := range tags {
		v := strings.TrimPrefix(t.Name, "v")
		if !semverLike(v) {
			continue
		}
		if best == "" || semverLess(best, v) {
			best = v
		}
	}
	return best, nil
}

func semverLike(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	for _, p := range parts {
		if _, err := strconv.Atoi(p); err != nil {
			return false
		}
	}
	return true
}

func semverLess(a, b string) bool {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(as) {
			av, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			bv, _ = strconv.Atoi(bs[i])
		}
		if av != bv {
			return av < bv
		}
	}
	return false
}

func downloadZip(url, dest string) error {
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("下载失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("下载 %s 失败: %s", url, resp.Status)
	}
	tmp, err := os.CreateTemp("", "nsoar-dep-*.zip")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, maxZipBytes+1))
	tmp.Close()
	if err != nil {
		return fmt.Errorf("下载写入失败: %v", err)
	}
	if n > maxZipBytes {
		return fmt.Errorf("依赖包超过 %dMB 上限", maxZipBytes>>20)
	}
	return extractZip(tmpName, dest)
}

func extractZip(zipPath, dest string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开 zip 失败: %v", err)
	}
	defer zr.Close()
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	root := filepath.Clean(dest) + string(os.PathSeparator)
	for _, f := range zr.File {
		name := filepath.FromSlash(f.Name)
		// 去掉压缩包顶层目录（repo-ref/）。
		if i := strings.IndexByte(name, os.PathSeparator); i >= 0 {
			name = name[i+1:]
		}
		if name == "" || strings.HasPrefix(name, ".git/") {
			continue
		}
		target := filepath.Join(dest, name)
		if !strings.HasPrefix(filepath.Clean(target)+string(os.PathSeparator), root) {
			return fmt.Errorf("zip 条目越界: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, io.LimitReader(rc, maxZipBytes))
		out.Close()
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// listCachedDeps 供诊断/测试用：返回项目依赖目录下已缓存的路径。
func listCachedDeps(projectRoot string) []string {
	base := filepath.Join(projectRoot, "pkg", "deps")
	var out []string
	entries, err := os.ReadDir(base)
	if err != nil {
		return out
	}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

// fetchRemoteClosure 递归下载远程依赖的 nsoar.mod 中声明的远程依赖。
// 返回 path → 版本选择；同一路径出现不同版本时报告冲突（不做 SAT 求解）。
func fetchRemoteClosure(root, importPath, constraint string, depth int, seen map[string]string) (map[string]string, error) {
	if depth > 8 {
		return nil, fmt.Errorf("依赖层级过深（>8）：%s", importPath)
	}
	ver, err := fetchDependency(root, importPath, constraint)
	if err != nil {
		return nil, err
	}
	if old, ok := seen[importPath]; ok {
		if old != ver {
			return nil, fmt.Errorf("版本冲突: %s 已选择 %s，又需要 %s（%s）", importPath, old, ver, constraint)
		}
		return map[string]string{importPath: old}, nil
	}
	seen[importPath] = ver
	out := map[string]string{importPath: ver}

	modPath := filepath.Join(root, "pkg", "deps", filepath.FromSlash(importPath), ver, "nsoar.mod")
	if _, err := os.Stat(modPath); err != nil {
		return out, nil
	}
	child, err := module.ParseModFile(modPath)
	if err != nil {
		return nil, fmt.Errorf("解析依赖 %s@%s 的 nsoar.mod 失败: %v", importPath, ver, err)
	}
	for dep, c := range child.Dependencies {
		if !isRemoteDependency(dep) {
			continue
		}
		sub, err := fetchRemoteClosure(root, dep, c, depth+1, seen)
		if err != nil {
			return nil, err
		}
		for k, v := range sub {
			if prev, ok := out[k]; ok && prev != v {
				return nil, fmt.Errorf("版本冲突: %s 需要 %s 与 %s", k, prev, v)
			}
			out[k] = v
		}
	}
	return out, nil
}
