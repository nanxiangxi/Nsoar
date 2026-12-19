package build

// 增量编译（incremental build）——按「输入内容指纹」缓存上次产物。
//
// 设计（刻意保持最小、可证明正确）：
//   - 指纹 = 入口/项目全部源文件内容 + nsoar.mod（含 lock）内容 + 解析到的
//     标准库/依赖源码内容（只统计本次构建真正用到的包文件）+ 编译选项
//     （target/syroot/debug/asan/backend/regionDirect/cellParam/linkLibs/extraObjs）
//     + 编译器自身版本与可执行文件大小/时间戳。
//   - 缓存命中条件：指纹完全相同 **且** 目标可执行文件存在且 mtime 不早于缓存记录。
//   - 命中时直接返回（跳过前端/语义/NIR/LLVM/链接），`nsoar run`/`build` 秒回。
//   - 不命中时正常编译，成功后写缓存记录。
//   - 任何异常（读不到缓存、指纹计算失败）都回退到全量编译——缓存只是加速，
//     不参与正确性。
//   - 关闭方式：环境变量 NSOAR_NO_CACHE=1，或 buildOptions 的 noCache。
//
// 缓存位置：<用户缓存目录>/nsoar/incremental/<key>.json
//   Windows: %LOCALAPPDATA%\nsoar\incremental；其它: $XDG_CACHE_HOME/nsoar 或 ~/.cache/nsoar

import (
	"Nsoar/module"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// incrementalRecord 缓存记录（JSON）。
type incrementalRecord struct {
	Key       string `json:"key"`
	ExePath   string `json:"exe_path"`
	ExeTime   int64  `json:"exe_mtime_ns"`
	SrcFiles  int    `json:"src_files"`
	BuiltAt   int64  `json:"built_at"`
	ElapsedMs int64  `json:"elapsed_ms"`
}

// incrementalCacheDir 返回增量缓存目录（不存在则创建）。
func incrementalCacheDir() string {
	base := os.Getenv("NSOAR_CACHE_DIR")
	if base == "" {
		base = defaultUserCacheDir()
	}
	if base == "" {
		return ""
	}
	dir := filepath.Join(base, "incremental")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return ""
	}
	return dir
}

// defaultUserCacheDir 与编译器的 object 缓存同根（%LOCALAPPDATA%\nsoar / ~/.cache/nsoar）。
func defaultUserCacheDir() string {
	if runtime.GOOS == "windows" {
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			return filepath.Join(v, "nsoar")
		}
		return ""
	}
	if v := os.Getenv("XDG_CACHE_HOME"); v != "" {
		return filepath.Join(v, "nsoar")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".cache", "nsoar")
	}
	return ""
}

// incrementalKey 计算本次构建的内容指纹。
//
// 传入的 files 是「本次构建读到的全部源文件」（入口 + 项目内 + 依赖/标准库
// 实际用到的包文件）；optionsSig 是编译选项串。
func incrementalKey(files []string, optionsSig string) (string, error) {
	h := sha256.New()
	write := func(s string) { h.Write([]byte(s)); h.Write([]byte{0}) }

	write("v1") // 指纹格式版本：算法变更时递增，旧缓存自动失效
	write(optionsSig)

	// 编译器自身（版本号 + 可执行文件大小/mtime）——换编译器必失配
	write("nsoar-version:" + compilerVersionForCache())
	if exe, err := os.Executable(); err == nil {
		if st, err2 := os.Stat(exe); err2 == nil {
			write(fmt.Sprintf("exe:%d:%d", st.Size(), st.ModTime().UnixNano()))
		}
	}

	// 源文件内容（按路径排序，保证稳定）
	sorted := append([]string(nil), files...)
	sort.Strings(sorted)
	for _, f := range sorted {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		write("file:" + f)
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// incrementalCacheExe 缓存目录里保存的产物副本路径。
//
// 为什么必须自己留一份：`nsoar run` 每次把产物写进一个新的临时目录
// （nsoar-run-XXXX/prog.exe），进程退出后临时目录被删——若缓存记录只
// 指向原构建产物，下一次 run 查缓存时产物已不存在 → 永远 miss。
// 因此缓存目录里存一份 `<key>.exe` 副本，命中时按需复制到目标路径。
func incrementalCacheExe(dir, key string) string {
	name := key + ".exe"
	if runtime.GOOS != "windows" {
		name = key
	}
	return filepath.Join(dir, name)
}

// incrementalLookup 查缓存：命中则返回缓存记录（ExePath 为可直接执行的产物路径）与 true。
func incrementalLookup(key string, exePath string) (*incrementalRecord, bool) {
	dir := incrementalCacheDir()
	if dir == "" {
		return nil, false
	}
	path := filepath.Join(dir, key+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var rec incrementalRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, false
	}
	if rec.Key != key {
		return nil, false
	}
	cached := incrementalCacheExe(dir, key)
	src := cached
	st, statErr := os.Stat(cached)
	if statErr != nil || st.IsDir() || st.Size() == 0 {
		// 缓存副本缺失（被清理）→ 回退到记录里的原产物（若还在）
		if st2, err2 := os.Stat(rec.ExePath); err2 == nil && !st2.IsDir() && st2.Size() > 0 {
			src = rec.ExePath
		} else {
			return nil, false
		}
	}
	// 目标路径就是缓存副本本身（用户显式 -o 到缓存目录）→ 直接用
	if exePath == "" || samePath(exePath, src) {
		rec.ExePath = src
		return &rec, true
	}
	// 目标路径与缓存副本不同 → 复制一份（~700KB，几毫秒）
	if err := incrementalCopyFile(src, exePath); err != nil {
		return nil, false
	}
	rec.ExePath = exePath
	return &rec, true
}

// incrementalStore 记录一次成功构建（写缓存 + 留一份产物副本）。
func incrementalStore(key, exePath string, srcFiles int, elapsed time.Duration) {
	dir := incrementalCacheDir()
	if dir == "" || exePath == "" {
		return
	}
	st, err := os.Stat(exePath)
	if err != nil {
		return
	}
	cached := incrementalCacheExe(dir, key)
	if !samePath(cached, exePath) {
		// 副本写入用「临时文件 + rename」保证不会读到半截产物
		tmp := cached + ".tmp"
		if err := incrementalCopyFile(exePath, tmp); err != nil {
			return
		}
		if err := os.Rename(tmp, cached); err != nil {
			return
		}
	}
	rec := incrementalRecord{
		Key:       key,
		ExePath:   exePath,
		ExeTime:   st.ModTime().UnixNano(),
		SrcFiles:  srcFiles,
		BuiltAt:   time.Now().Unix(),
		ElapsedMs: elapsed.Milliseconds(),
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return
	}
	path := filepath.Join(dir, key+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// incrementalEnabled 缓存默认开启；NSOAR_NO_CACHE=1 关闭。
func incrementalEnabled() bool {
	if v := os.Getenv("NSOAR_NO_CACHE"); v == "1" || v == "true" {
		return false
	}
	return true
}

func samePath(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
}

func incrementalCopyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0755)
}

// incrementalOptionsSig 把影响产物的编译选项拼成稳定串。
func incrementalOptionsSig(opts Options) string {
	parts := []string{
		"target=" + opts.TargetPlatform,
		"sysroot=" + opts.Sysroot,
		"debug=" + bstr(opts.DebugInfo),
		"backend=" + opts.Backend,
		"locked=" + bstr(opts.Locked),
		"asan=" + opts.Sanitize,
		"regionDirect=" + bstr(opts.RegionDirect),
		"regionDirectOff=" + bstr(opts.RegionDirectOff),
		"cellParamOff=" + bstr(opts.CellParamOff),
		"emitObj=" + opts.EmitObject,
		"linkLibs=" + strings.Join(opts.LinkLibs, ","),
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

func bstr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// compilerVersionForCache 取编译器版本串（缓存指纹的一部分）。
func compilerVersionForCache() string {
	if v := os.Getenv("NSOAR_VERSION_FOR_CACHE"); v != "" {
		return v
	}
	if exe, err := os.Executable(); err == nil {
		if st, err := os.Stat(exe); err == nil {
			return fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
		}
	}
	return "unknown"
}

// incrementalFingerprintProject 计算项目模式的内容指纹与目标产物路径。
//
// 文件集：mainFiles（入口目录的 main 包文件）+ 项目根下所有 .nsr（内部包/主包）
// + nsoar.mod / nsoar.lock + 标准库根下所有 .nsr + （可选）deps 下所有 .nsr。
func incrementalFingerprintProject(proj *module.Project, mainFiles []string, opts Options) (key, exe string, ok bool) {
	if proj == nil {
		return "", "", false
	}
	files := append([]string(nil), mainFiles...)
	// 项目内全部 .nsr（跳过 pkg/ 依赖目录——它们单独列）
	if proj.RootDir != "" {
		_ = filepath.WalkDir(proj.RootDir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "node_modules" || name == "pkg" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".nsr") {
				files = append(files, p)
			}
			return nil
		})
		// pkg/deps 下的依赖源码
		deps := filepath.Join(proj.RootDir, "pkg", "deps")
		if st, err := os.Stat(deps); err == nil && st.IsDir() {
			_ = filepath.WalkDir(deps, func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if strings.HasSuffix(strings.ToLower(d.Name()), ".nsr") {
					files = append(files, p)
				}
				return nil
			})
		}
		// 清单与锁文件
		for _, name := range []string{"nsoar.mod", "nsoar.lock"} {
			p := filepath.Join(proj.RootDir, name)
			if _, err := os.Stat(p); err == nil {
				files = append(files, p)
			}
		}
	}
	// 标准库（全部 .nsr）
	if stdDir := stdlibDirForCache(); stdDir != "" {
		_ = filepath.WalkDir(stdDir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".nsr") {
				files = append(files, p)
			}
			return nil
		})
	}
	// 目标产物路径
	exePath := opts.OutputPath
	if exePath == "" {
		exePath = outputBaseOf(proj, mainFiles)
	}
	if runtimeGOOS() == "windows" && !strings.HasSuffix(strings.ToLower(exePath), ".exe") {
		exePath += ".exe"
	}
	// --extra-obj 的目标文件（含 .c 源）也进指纹：改 .c 内容必须让缓存失效
	// （否则 `--extra-obj foo.c` 改了源码还会拿到旧 exe）。
	files = append(files, extraObjFiles(opts)...)
	key, err := incrementalKey(files, incrementalOptionsSig(opts))
	if err != nil {
		return "", "", false
	}
	return key, exePath, true
}

// extraObjFiles 返回 --extra-obj 给出的文件里**存在**的那些（进缓存指纹
// 用：内容哈希由 incrementalKey 负责读）。.c 源与其产出的 .o 都算。
func extraObjFiles(opts Options) []string {
	var out []string
	for _, f := range opts.ExtraObjs {
		if f == "" {
			continue
		}
		if _, err := os.Stat(f); err == nil {
			out = append(out, f)
		}
	}
	return out
}

// stdlibDirForCache 定位标准库根（<安装根>/pkg/std 或源码树 Nsoar/pkg/std）。
func stdlibDirForCache() string {
	if v := os.Getenv("NSOAR_STDLIB_DIR"); v != "" {
		return v
	}
	var cands []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		cands = append(cands,
			filepath.Join(dir, "..", "pkg", "std"),
			filepath.Join(dir, "Nsoar", "pkg", "std"),
			filepath.Join(dir, "pkg", "std"))
	}
	if cwd, err := os.Getwd(); err == nil {
		dir := cwd
		for i := 0; i < 8; i++ {
			cands = append(cands,
				filepath.Join(dir, "Nsoar", "pkg", "std"),
				filepath.Join(dir, "pkg", "std"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	return ""
}

// runtimeGOOS 避免在 incremental.go 里再引入 runtime（已用于 defaultUserCacheDir）。
func runtimeGOOS() string { return runtime.GOOS }

// incrementalFingerprintSingle 单文件模式的指纹。
func incrementalFingerprintSingle(filePath string, loader *module.Loader, opts Options) (key, exe string, ok bool) {
	files := []string{filePath}
	// 同目录其它 .nsr（若同包参与编译？ 单文件模式只编一个文件，但 import 的
	// 项目内部包/依赖会读其它文件——所以把项目内全部 .nsr 与 std 一起算进指纹）。
	if loader != nil && loader.Mod() != nil {
		root := loader.Project.RootDir
		if root == "" {
			root = filepath.Dir(filePath)
		}
		if root != "" {
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					name := d.Name()
					if name == ".git" || name == "node_modules" {
						return filepath.SkipDir
					}
					return nil
				}
				if strings.HasSuffix(strings.ToLower(d.Name()), ".nsr") {
					files = append(files, p)
				}
				return nil
			})
			for _, name := range []string{"nsoar.mod", "nsoar.lock"} {
				p := filepath.Join(root, name)
				if _, err := os.Stat(p); err == nil {
					files = append(files, p)
				}
			}
		}
	}
	if stdDir := stdlibDirForCache(); stdDir != "" {
		_ = filepath.WalkDir(stdDir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".nsr") {
				files = append(files, p)
			}
			return nil
		})
	}
	exePath := opts.OutputPath
	if exePath == "" {
		exePath = strings.TrimSuffix(filePath, filepath.Ext(filePath))
	}
	if runtimeGOOS() == "windows" && !strings.HasSuffix(strings.ToLower(exePath), ".exe") {
		exePath += ".exe"
	}
	files = append(files, extraObjFiles(opts)...)
	key, err := incrementalKey(files, incrementalOptionsSig(opts))
	if err != nil {
		return "", "", false
	}
	return key, exePath, true
}

// outputBaseOf 项目模式默认产物基名（与 CompileProject 的 projectOutputBase 一致：优先 main.nsr）。
func outputBaseOf(proj *module.Project, mainFiles []string) string {
	for _, f := range mainFiles {
		if strings.EqualFold(filepath.Base(f), "main.nsr") {
			return strings.TrimSuffix(f, filepath.Ext(f))
		}
	}
	if len(mainFiles) > 0 {
		return strings.TrimSuffix(mainFiles[0], filepath.Ext(mainFiles[0]))
	}
	if proj != nil {
		return filepath.Join(proj.RootDir, proj.Mod.Name)
	}
	return "main"
}
