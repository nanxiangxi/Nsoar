# 移动端 smoke 套件

用于把 Android / iOS / HarmonyOS 从「可出产物」(C) 推到「运行冒烟」(B)。

每个用例是一个普通 Nsoar 程序：

- `hello`：运行时 + 控制台
- `concurrency`：spawn/channel，覆盖平台线程/futex/ulock 桩
- `file`：应用沙箱内的文件读写
- `net_client`：客户端连接（连关闭端口，输出确定），覆盖 socket 桩
- `tls_reject`：必须**编译失败**并给出目标平台能力诊断，验证门禁

脚本 `examples/test/mobile_smoke.sh` 默认对每个目标只做交叉构建；设置
`MOBILE_RUN_CMD=<可执行脚本>` 后会把生成的可执行文件路径作为参数调用它，
并把 stdout 与同名的 `.expected` 比对。这样既可在 CI 做 build-only，
也可在模拟器/真机上做 run-smoke。
