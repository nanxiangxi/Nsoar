import NsoarVer.Backend.X64

namespace NsoarVer.Backend

open NsoarVer.Core

/-- 基本块终止符：`jzReg r l` 在寄存器 r 为 0 时跳到 l，否则落到下一块。 -/
inductive XTerm where
  | jmp (l : Nat)
  | jzReg (r : XReg) (l : Nat)
  | halt

structure XBlock where
  instrs : List XI
  term : XTerm

abbrev XCFG := List XBlock

/-- 顺序执行一组指令。 -/
def xrunList : List XI → XState → XOutcome
  | [], s => .ok s
  | i :: rest, s =>
      match xstep i s with
      | .ok s1 => xrunList rest s1
      | .err => .err

/-- 基本块程序执行。标签是块的绝对编号；`halt` 是约定的终止标签
    （可以指向块列表末尾之外，语义为 `ok`）。 -/
def runBlocks (blocks : XCFG) (base halt : Nat) : Nat → Nat → XState → XOutcome
  | 0, _, _ => .err
  | fuel + 1, pc, s =>
      if pc = halt then .ok s
      else if pc < base then .err
      else
        match blocks[pc - base]? with
        | none => .err
        | some b =>
            match xrunList b.instrs s with
            | .err => .err
            | .ok s1 =>
                match b.term with
                | .halt => .ok s1
                | .jmp l => runBlocks blocks base halt fuel l s1
                | .jzReg r l =>
                    if s1.regs r = 0 then
                      runBlocks blocks base halt fuel l s1
                    else
                      runBlocks blocks base halt fuel (pc + 1) s1

/-- 结构化目标程序需要的块数。 -/
def numBlocks : XProg → Nat
  | .nil => 1
  | .seq _ rest => 1 + numBlocks rest
  | .ifZero t e => 1 + numBlocks t + numBlocks e

/-- 把结构化 XProg 展开为基本块 CFG。
    `ifZero` 的 then/else 都跳向同一个 `halt`（程序出口）。 -/
def compileAt (p : XProg) (base halt : Nat) : XCFG :=
  match p with
  | .nil => [{ instrs := [], term := .jmp halt }]
  | .seq i rest =>
      { instrs := [i], term := .jmp (base + 1) } :: compileAt rest (base + 1) halt
  | .ifZero t e =>
      let bt := compileAt t (base + 1) halt
      let be := compileAt e (base + 1 + numBlocks t) halt
      { instrs := [.popReg .rax], term := .jzReg .rax (base + 1 + numBlocks t) }
        :: bt ++ be

/-- 顶层 CFG：入口 0，出口标签为块数。 -/
def compileCFG (p : XProg) : XCFG :=
  compileAt p 0 (numBlocks p)

end NsoarVer.Backend
