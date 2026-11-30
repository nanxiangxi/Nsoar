import NsoarVer.Backend.Asm

namespace NsoarVer.Backend

open NsoarVer.Core

/-- 表达式编译：结果留在栈顶。 -/
def compileExpr : Expr → AProg
  | .const n => .seq (.pushConst n) .nil
  | .var x => .seq (.pushVar x) .nil
  | .add a b =>
      (compileExpr a).append ((compileExpr b).append (.seq .add .nil))
  | .load p =>
      (compileExpr p).append (.seq .load .nil)
  | .alloc n =>
      (compileExpr n).append (.seq .alloc .nil)

mutual
  /-- 语句编译。循环在 M0.5 不接纳（检查器也拒绝）。 -/
  def compileInstr : Instr → Option AProg
    | .skip => some .nil
    | .set x e => some ((compileExpr e).append (.seq (.popVar x) .nil))
    | .free e => some ((compileExpr e).append (.seq .free .nil))
    | .store p v =>
        some ((compileExpr p).append ((compileExpr v).append (.seq .store .nil)))
    | .ite c t e =>
        match compileProgram t, compileProgram e with
        | some pt, some pe => some ((compileExpr c).append (.ifZero pt pe))
        | _, _ => none
    | .while _ _ => none
  termination_by i => sizeOf i

  /-- 程序编译。 -/
  def compileProgram : Program → Option AProg
    | [] => some .nil
    | i :: rest =>
        match compileInstr i, compileProgram rest with
        | some pi, some pr => some (pi.append pr)
        | _, _ => none
  termination_by p => sizeOf p
end

end NsoarVer.Backend
