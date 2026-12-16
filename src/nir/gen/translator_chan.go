package nirgen

import (
	"Nsoar/nir"
	"Nsoar/parser"
	"reflect"
)

// ============================================================================
// 通道发送端身份的放弃（MAL §5.2.3「spawn 生产者后自己收」）
//
// 语义：`val ch := chan.new(n)` 的句柄本身占一个发送端计数；把它 clone
// 给生产者后，主线程在开始 recv 之前应当**放弃**自己的发送端身份——
// 这样「最后一个生产者结束」时 sender_refs 才归零、通道自动关闭。
//
// 为什么必须放在**语句之外**：recv 通常写在循环体里（`for running { recv }`）。
// 若把 release 发射在 recv 指令旁边，它就会在循环里每轮执行一次，
// sender_refs 被减成负数 → 通道在第一个任务结束时就被关闭
// （实测 spawn_join 20 万任务：报「向已关闭的通道发送」，约一半运行失败）。
//
// 因此这里在「包含首个 recv 的那条语句」**之前**发射，语句是 for 时
// 恰好落在循环 preheader 位置，只执行一次。
// ============================================================================

// emitChanSenderReleases 若 stmt 内含「此前 clone 过、还没释放」的通道
// 变量的 recv 调用，就在本语句之前发射一次 nsoar_chan_release_sender。
func (t *Translator) emitChanSenderReleases(fn *nir.Function, block *nir.BasicBlock, stmt parser.Stmt) {
	if len(t.clonedChans) == 0 || stmt == nil {
		return
	}
	for _, name := range recvTargetsIn(stmt) {
		if !t.clonedChans[name] || t.releasedChans[name] {
			continue
		}
		// 变量名必须是本函数的局部/形参（能翻译成值）。
		if _, ok := t.varTypes[name]; !ok {
			if t.lookupGlobal(name) == nil {
				continue
			}
		}
		t.releasedChans[name] = true
		handle := t.translateExpr(fn, block, &parser.Identifier{Value: name})
		block.AddInst(&nir.CallInst{Func: "nsoar_chan_release_sender",
			Args: []nir.Value{handle}, RetType: "void"})
	}
}

// recvTargetsIn 返回语句 AST 中所有 `x.recv(...)` 的接收者变量名。
func recvTargetsIn(node interface{}) []string {
	var out []string
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if !v.IsValid() {
			return
		}
		switch v.Kind() {
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Ptr:
			if v.IsNil() {
				return
			}
			p := v.Pointer()
			if seen[p] {
				return
			}
			seen[p] = true
			if call, ok := v.Interface().(*parser.CallExpr); ok {
				if infix, isInfix := call.Func.(*parser.InfixExpr); isInfix && infix.Operator == "." {
					if left, isID := infix.Left.(*parser.Identifier); isID {
						if right, isRID := infix.Right.(*parser.Identifier); isRID && right.Value == "recv" {
							out = append(out, left.Value)
						}
					}
				}
			}
			walk(v.Elem())
		case reflect.Struct:
			tp := v.Type()
			for i := 0; i < v.NumField(); i++ {
				if tp.Field(i).PkgPath != "" {
					continue
				}
				walk(v.Field(i))
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(node))
	return out
}
