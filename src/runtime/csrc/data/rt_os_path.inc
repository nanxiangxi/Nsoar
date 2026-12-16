/* ============================================================================
 * 环境变量 / 目录 / 路径 / 标准输入整体读取
 *
 * 供标准库 os / io 使用：
 *   os.Getenv, os.Setenv, os.CurrentDir,
 *   os.IsDir, os.Mkdir, os.MkdirAll, os.ListDir,
 *   os.RenameFile, os.CopyFile,
 *   os.PathJoin, os.PathBase, os.PathDir, os.PathExt,
 *   io.ReadAll
 * ============================================================================ */

/* ============================================================================
 * 平台垫片（D248）：只承载**构建期**差异，不含策略
 *
 * 环境变量 / 目录 / 文件操作本身都已迁到 Nsoar（src/runtime/nsr/mem.nsr）：
 * getenv / _putenv_s / _getcwd / _mkdir / _rmdir / rename / fopen+fread+fwrite
 * 全是普通 libc 调用，Nsoar 用 `extern fn` 直接调即可。
 *
 * 真正必须留在这两处 C 的，是**结构体布局跨平台不同**的调用：
 *   · stat()：Windows 的 struct _stat64 与 POSIX 的 struct stat 字段布局不同
 *   · 目录遍历：FindFirstFileA + WIN32_FIND_DATAA vs opendir + struct dirent
 * 把布局知识塞进 Nsoar 只会让它跟着平台漂移，所以留在这里。
 * ============================================================================ */

/* 路径是否存在（文件或目录都算）。跨平台统一用 stat，避免 Windows 的
 * fopen 打不开目录导致 os.FileExists(dir) 误报 false。 */
long long nsoar_plat_path_exists(const char* path) {
    if (!path || !*path) return 0;
#ifdef _WIN32
    struct _stat64 st;
    return _stat64(path, &st) == 0;
#else
    struct stat st;
    return stat(path, &st) == 0;
#endif
}

/* 路径是否为目录（stat 的 S_IFDIR 判定）。 */
long long nsoar_plat_is_dir(const char* path) {
    if (!path || !*path) return 0;
#ifdef _WIN32
    struct _stat64 st;
    if (_stat64(path, &st) != 0) return 0;
    return (st.st_mode & _S_IFMT) == _S_IFDIR ? 1 : 0;
#else
    struct stat st;
    if (stat(path, &st) != 0) return 0;
    return (st.st_mode & S_IFMT) == S_IFDIR ? 1 : 0;
#endif
}

/* 列出目录条目（不含 "." / ".."）；不可读返回空数组。
 * 两遍扫描：先计数（才能一次分配精确的数组），再填充。 */
char* nsoar_plat_list_dir(const char* path) {
    char* empty = nsoar_array_new(8, 0);
    if (!path || !*path) return empty;
    long long count = 0;
#ifdef _WIN32
    char pattern[4096];
    snprintf(pattern, sizeof(pattern), "%s\\*", path);
    WIN32_FIND_DATAA fd;
    HANDLE h = FindFirstFileA(pattern, &fd);
    if (h == INVALID_HANDLE_VALUE) return empty;
    do {
        if (strcmp(fd.cFileName, ".") == 0 || strcmp(fd.cFileName, "..") == 0) continue;
        count++;
    } while (FindNextFileA(h, &fd));
    FindClose(h);

    char* arr = nsoar_array_new(8, count);
    long long idx = 0;
    h = FindFirstFileA(pattern, &fd);
    if (h != INVALID_HANDLE_VALUE) {
        do {
            if (strcmp(fd.cFileName, ".") == 0 || strcmp(fd.cFileName, "..") == 0) continue;
            char* name = nsoar_string_new(fd.cFileName, (long long)strlen(fd.cFileName));
            memcpy(arr + idx * 8, &name, 8);
            idx++;
        } while (FindNextFileA(h, &fd));
        FindClose(h);
    }
    return arr;
#else
    DIR* d = opendir(path);
    if (!d) return empty;
    struct dirent* ent;
    while ((ent = readdir(d)) != NULL) {
        if (strcmp(ent->d_name, ".") == 0 || strcmp(ent->d_name, "..") == 0) continue;
        count++;
    }
    rewinddir(d);
    char* arr = nsoar_array_new(8, count);
    long long idx = 0;
    while ((ent = readdir(d)) != NULL) {
        if (strcmp(ent->d_name, ".") == 0 || strcmp(ent->d_name, "..") == 0) continue;
        char* name = nsoar_string_new(ent->d_name, (long long)strlen(ent->d_name));
        memcpy(arr + idx * 8, &name, 8);
        idx++;
    }
    closedir(d);
    return arr;
#endif
}

/* io.ReadAll（读 stdin 到 EOF）已迁到 Nsoar（mem.nsr / ioReadAll，D248）。 */
char* nsoar_io_read_all(void);

/* ---- 环境变量 / 工作目录 / 目录创建删除（D316）----
 * 这几个原语原先由 Nsoar 侧直接 extern Windows 专用 API
 * （_putenv_s / _getcwd / _mkdir / _rmdir），导致 Linux 目标链接失败。
 * 统一收到平台层，用 #ifdef 分派——与 is_dir / list_dir 的做法一致。 */

long long nsoar_plat_setenv(const char* name, const char* value) {
    if (!name || !*name) return 0;
    if (!value) value = "";
#ifdef _WIN32
    return _putenv_s(name, value) == 0 ? 1 : 0;
#else
    return setenv(name, value, 1) == 0 ? 1 : 0;
#endif
}

/* 当前工作目录写入调用方缓冲（size 字节）；失败返回 0。 */
long long nsoar_plat_getcwd(char* buf, long long size) {
    if (!buf || size <= 0) return 0;
#ifdef _WIN32
    return _getcwd(buf, (int)size) ? 1 : 0;
#else
    return getcwd(buf, (size_t)size) ? 1 : 0;
#endif
}

/* 创建目录（已存在不算失败）；成功返回 1。 */
long long nsoar_plat_mkdir(const char* path) {
    if (!path || !*path) return 0;
#ifdef _WIN32
    if (_mkdir(path) == 0) return 1;
#else
    if (mkdir(path, 0755) == 0) return 1;
#endif
    return nsoar_plat_is_dir(path); /* 已存在且是目录 → 成功 */
}

/* 删除空目录；成功返回 1。 */
long long nsoar_plat_rmdir(const char* path) {
    if (!path || !*path) return 0;
#ifdef _WIN32
    return _rmdir(path) == 0 ? 1 : 0;
#else
    return rmdir(path) == 0 ? 1 : 0;
#endif
}

/* 重命名/移动文件，目标已存在时覆盖（与 POSIX rename 语义一致）。
 * Windows 的 rename() 在目标存在时失败，必须用 MoveFileExA +
 * MOVEFILE_REPLACE_EXISTING。 */
long long nsoar_plat_rename(const char* from, const char* to) {
    if (!from || !*from || !to || !*to) return 0;
#ifdef _WIN32
    return MoveFileExA(from, to, MOVEFILE_REPLACE_EXISTING) ? 1 : 0;
#else
    return rename(from, to) == 0 ? 1 : 0;
#endif
}

/* ---- socket 关闭（D316）----
 * Windows 的 socket 关闭是 closesocket()（Winsock），POSIX 是 close()。
 * Nsoar 侧只认统一名字 nsoar_plat_sock_close / _shutdown。 */
long long nsoar_plat_sock_close(long long s) {
#ifdef _WIN32
    return closesocket((SOCKET)s) == 0 ? 0 : -1;
#else
    return close((int)s) == 0 ? 0 : -1;
#endif
}

long long nsoar_plat_sock_shutdown(long long s, long long how) {
#ifdef _WIN32
    return shutdown((SOCKET)s, (int)how) == 0 ? 0 : -1;
#else
    return shutdown((int)s, (int)how) == 0 ? 0 : -1;
#endif
}

/* 文件最后修改时间（毫秒；失败 -1）。
 * Windows _stat64 的 st_mtime 只有秒精度，返回 seconds*1000；
 * POSIX 同样使用 st_mtime（秒）以保持跨平台一致。 */
long long nsoar_plat_file_mtime_ms(const char* path) {
    if (!path || !*path) return -1;
#ifdef _WIN32
    struct _stat64 st;
    if (_stat64(path, &st) != 0) return -1;
    return (long long)st.st_mtime * 1000;
#else
    struct stat st;
    if (stat(path, &st) != 0) return -1;
    return (long long)st.st_mtime * 1000;
#endif
}

/* 文件权限位（失败 -1）。
 * POSIX：st_mode & 07777。
 * Windows：_stat64 只有只读位；目录合成 0755，可写文件 0644，只读文件 0444。 */
long long nsoar_plat_file_mode(const char* path) {
    if (!path || !*path) return -1;
#ifdef _WIN32
    struct _stat64 st;
    if (_stat64(path, &st) != 0) return -1;
    if ((st.st_mode & _S_IFMT) == _S_IFDIR) return 0755;
    if (st.st_mode & _S_IWRITE) return 0644;
    return 0444;
#else
    struct stat st;
    if (stat(path, &st) != 0) return -1;
    return (long long)(st.st_mode & 07777);
#endif
}

/* ---- 本地编码 ↔ UTF-8 转换（D440）----
 *
 * Windows 下目录遍历（FindFirstFileA / _stat64 / fopen 等 ANSI API）返回的
 * 文件名是**本地代码页（中文环境为 GBK）**字节，而 Nsoar 源码/文档内容是
 * UTF-8。两者混用会让中文文件名进入输出文本时变成乱码（网站导航、日志等）。
 *
 * 这里提供 本地编码 → UTF-8 的单向转换，供 Nsoar 侧在**输出边界**把从文件
 * 系统拿到的名字转成 UTF-8。POSIX 上本地编码就是 UTF-8，恒等返回。
 *
 * 返回 malloc 的临时缓冲（调用方负责；Nsoar 侧包成 string 后立即 free）。 */
char* nsoar_plat_local_to_utf8(const char* s) {
    if (!s) return NULL;
#ifdef _WIN32
    int wlen = MultiByteToWideChar(CP_ACP, 0, s, -1, NULL, 0);
    if (wlen <= 0) return NULL;
    wchar_t* wbuf = (wchar_t*)malloc(sizeof(wchar_t) * wlen);
    if (!wbuf) return NULL;
    if (MultiByteToWideChar(CP_ACP, 0, s, -1, wbuf, wlen) <= 0) {
        free(wbuf);
        return NULL;
    }
    int ulen = WideCharToMultiByte(CP_UTF8, 0, wbuf, -1, NULL, 0, NULL, NULL);
    if (ulen <= 0) {
        free(wbuf);
        return NULL;
    }
    char* out = (char*)malloc((size_t)ulen);
    if (!out) {
        free(wbuf);
        return NULL;
    }
    if (WideCharToMultiByte(CP_UTF8, 0, wbuf, -1, out, ulen, NULL, NULL) <= 0) {
        free(out);
        free(wbuf);
        return NULL;
    }
    free(wbuf);
    return out;
#else
    size_t n = strlen(s);
    char* out = (char*)malloc(n + 1);
    if (!out) return NULL;
    memcpy(out, s, n + 1);
    return out;
#endif
}
