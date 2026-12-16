# Nsoar

Nsoar 是一门编译时内存安全语言。语言的抽象层建立在物理内存之上：地址、指针、手动释放这些概念被整体消除，只留下值、数组、Map、结构体、字符串与它们的复制 / 移动；越界、悬垂、双重释放、泄漏、数据竞争在编译期拒绝。

## 仓库内容

| 目录 | 内容 |
|---|---|
| `src/` | 编译器源码（Go）：lexer / parser / semantic / NIR / codegen / CLI |
| `Nsoar/pkg/std/` | 标准库（28 个包） |
| `website/` | 官网与文档站（文档内容在 `website/content/`，由 Nsoar 自举生成器构建） |
| `examples/` | 测试与基准：`test/conformance`（语法符合性用例）、`bench/`（Nsoar / Go / Rust 基准）、`demo/` 与 `tools/` |
| `packaging/` | 发布与安装：`package.sh`（六平台 zip 打包）、`install.sh` / `install.ps1`（官网下载页引用的一键安装脚本）、`zipdir.ps1` |

## 构建编译器

需要 Go 1.21+：

```bash
cd src
go build -o ../Nsoar/bin/nsoar .
```

Windows 上产物为 `nsoar.exe`：

```bash
cd src
go build -o ../Nsoar/bin/nsoar.exe .
```

## 使用

```bash
nsoar version
nsoar build main.nsr        # 编译单文件
nsoar run main.nsr          # 编译并运行
nsoar test .                # 运行测试
```

安装与完整文档见官网（`website/`）。

## 重建官网

先按上一步把编译器构建到 `Nsoar/bin/nsoar`（Windows 为 `nsoar.exe`），然后：

```bash
bash website/build.sh
```

生成结果在 `website/dist/`。

## 相关仓库

- IntelliJ IDEA 插件：[nanxiangxi/Nsoar-idea-plugin](https://github.com/nanxiangxi/Nsoar-idea-plugin)
