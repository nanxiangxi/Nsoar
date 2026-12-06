# cfg

INI/TOML-lite 配置解析 CLI（真实项目验证用例）。

```bash
nsoar build examples/tools/cfg -o cfg
./cfg list app.cfg
./cfg list app.cfg -json
./cfg get app.cfg db.port
./cfg keys app.cfg
```

- `#`/`;` 注释、`[section]`、`key = value`；
- 带引号字符串支持 `\n \t \r \" \`，未加引号按整数/bool/字符串推断；
- section 内键以 `section.key` 暴露，`list/keys` 排序；
- 语法错误带 `文件:行号` 诊断并以退出码 1 结束；`get` 缺失键退出码 1。
