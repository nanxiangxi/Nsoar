# svm

文本字节码的栈式虚拟机（真实项目验证用例）。

```bash
nsoar build examples/tools/svm -o svm
./svm testdata/fact.svm     # 3628800
```

指令：`push N`、`pop`、`dup`、`swap`、`neg`、`add/sub/mul/div/mod`、
`eq/lt/gt`、`load/store 槽号`、`jmp/jz/jnz 标签`、`print`、`halt`；
`#` 注释，`name:` 标签，局部槽按需扩展。

解析期拒绝未知指令/标签/非整数操作数；运行期检测栈下溢、除零、槽越界，
错误写到 stderr 并以退出码 1 结束。
