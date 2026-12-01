package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"strings"
)

// DeclFactParam 声明事实中的形参。
type DeclFactParam struct {
	Name string
	Type string
}

// DeclFactFunc 函数/方法的语义签名事实。
type DeclFactFunc struct {
	Name     string
	Params   []DeclFactParam
	Return   string
	Pos      core.SourcePos
	IsMethod bool
}

// DeclFactMember 结构体字段的语义事实。
type DeclFactMember struct {
	Name string
	Type string
	Pos  core.SourcePos
}

// DeclFactType 结构体/枚举类型的语义事实。
type DeclFactType struct {
	Name    string
	Fields  []DeclFactMember
	Methods []DeclFactFunc
	Pos     core.SourcePos
}

// DeclFacts 语义分析阶段导出的声明事实（LSP 等项目工具使用）。
//
// 与 AST 扫描不同，这里记录的是**编译器解析后的类型**：
//   - 字段类型来自 core.Type.String()
//   - 函数/方法签名来自符号表中的 core.TypeFunc
//
// 正常编译不填充（RecordTypes 关闭），零额外开销。
type DeclFacts struct {
	Types       map[string]*DeclFactType
	Funcs       map[string]*DeclFactFunc
	Interfaces  map[string]*DeclFactInterface
	Constraints map[string]string // "owner.typeParam" → 约束接口名
}

// DeclFactInterface 接口的语义签名事实（用于约束/动态类型查询）。
type DeclFactInterface struct {
	Name    string
	Methods []DeclFactFunc
	Pos     core.SourcePos
}

func newDeclFacts() *DeclFacts {
	return &DeclFacts{
		Types:       map[string]*DeclFactType{},
		Funcs:       map[string]*DeclFactFunc{},
		Interfaces:  map[string]*DeclFactInterface{},
		Constraints: map[string]string{},
	}
}

// ensureType 返回（必要时创建）类型事实。
func (d *DeclFacts) ensureType(name string, pos core.SourcePos) *DeclFactType {
	t := d.Types[name]
	if t == nil {
		t = &DeclFactType{Name: name, Pos: pos}
		d.Types[name] = t
	}
	return t
}

// recordFunc 记录函数/方法的语义签名；方法按接收者类型挂到类型事实下。
// pkg 非空时为导入包声明，类型/方法键加包前缀，避免跨包同名冲突。
func (d *DeclFacts) recordFunc(stmt *parser.FnStmt, paramTypes []*core.Type, retType *core.Type, pkg string) {
	if d == nil || stmt == nil || stmt.Name == nil {
		return
	}
	f := &DeclFactFunc{
		Name: stmt.Name.Value,
		Pos:  stmt.GetPos(),
	}
	qualify := func(name string) string {
		if pkg != "" && !strings.HasPrefix(name, pkg+".") {
			return pkg + "." + name
		}
		return name
	}
	if retType != nil {
		f.Return = retType.String()
	}
	for i, p := range stmt.Params {
		name := ""
		if p.Name != nil {
			name = p.Name.Value
		}
		typ := ""
		if i < len(paramTypes) && paramTypes[i] != nil {
			typ = paramTypes[i].String()
		}
		f.Params = append(f.Params, DeclFactParam{Name: name, Type: typ})
	}
	if stmt.Receiver != nil {
		f.IsMethod = true
		owner := ""
		// impl 收集时会把方法名改写为 "Type.method"；优先用它确定接收者，
		// 因为 `fn self` 语法的 Receiver.TypeName 是字面量 "self"。
		if i := strings.LastIndexByte(f.Name, '.'); i > 0 {
			owner = f.Name[:i]
			// 方法名现携带命名空间（主程序为 "main.Type.method"，包内为
			// "pkg.Type.method"）。owner 只保留类型部分，交给 qualify 统一
			// 决定是否补包前缀，避免 "main.main.Point" 这类双前缀。
			if pkg == "" {
				owner = strings.TrimPrefix(owner, "main.")
			} else {
				owner = strings.TrimPrefix(owner, pkg+".")
			}
			f.Name = f.Name[i+1:]
		} else if stmt.Receiver.TypeName != nil && stmt.Receiver.TypeName.Value != "self" {
			owner = stmt.Receiver.TypeName.Value
		}
		if owner != "" {
			owner = qualify(owner)
			t := d.ensureType(owner, stmt.GetPos())
			// 同一方法可能被多次收集（别名/重复加载），按方法名去重。
			for i := range t.Methods {
				if t.Methods[i].Name == f.Name {
					return
				}
			}
			t.Methods = append(t.Methods, *f)
			return
		}
	}
	d.Funcs[qualify(f.Name)] = f
}

// recordStruct 记录结构体字段的解析类型；字段类型来自符号表而非源码文本。
func (d *DeclFacts) recordStruct(stmt *parser.StructStmt, sym *Symbol, pkg string) {
	if d == nil || stmt == nil || stmt.Name == nil || sym == nil || sym.Type == nil {
		return
	}
	name := stmt.Name.Value
	if pkg != "" && !strings.HasPrefix(name, pkg+".") {
		name = pkg + "." + name
	}
	t := d.ensureType(name, stmt.Name.GetPos())
	if len(t.Fields) > 0 {
		return
	}
	for i, f := range stmt.Fields {
		if f.Name == nil || i >= len(sym.Type.Fields) {
			continue
		}
		typ := ""
		if sym.Type.Fields[i].Type != nil {
			typ = sym.Type.Fields[i].Type.String()
		}
		t.Fields = append(t.Fields, DeclFactMember{
			Name: f.Name.Value,
			Type: typ,
			Pos:  f.Name.GetPos(),
		})
	}
}

// recordInterface 记录接口方法的解析签名；约束检查与 LSP 成员补全共用。
func (d *DeclFacts) recordInterface(stmt *parser.InterfaceStmt, methods []DeclFactFunc, pkg string) {
	if d == nil || stmt == nil || stmt.Name == nil {
		return
	}
	name := stmt.Name.Value
	if pkg != "" && !strings.HasPrefix(name, pkg+".") {
		name = pkg + "." + name
	}
	it := d.Interfaces[name]
	if it == nil {
		it = &DeclFactInterface{Name: name, Pos: stmt.GetPos()}
		d.Interfaces[name] = it
	}
	it.Methods = append(it.Methods, methods...)
}

// recordGenericStruct 记录泛型实例的具体字段/方法签名。
func (d *DeclFacts) recordGenericStruct(canonical string, fields []core.StructField, declFields []parser.StructFieldDef, pos core.SourcePos, pkg string) {
	if d == nil || canonical == "" {
		return
	}
	if pkg != "" && !strings.HasPrefix(canonical, pkg+".") {
		canonical = pkg + "." + canonical
	}
	t := d.ensureType(canonical, pos)
	if len(t.Fields) > 0 {
		return
	}
	for i, f := range fields {
		if i >= len(declFields) {
			break
		}
		typ := ""
		if f.Type != nil {
			typ = f.Type.String()
		}
		p := declFields[i].Name.GetPos()
		t.Fields = append(t.Fields, DeclFactMember{Name: f.Name, Type: typ, Pos: p})
	}
}

// recordGenericMethod 记录泛型实例方法的解析签名。
func (d *DeclFacts) recordGenericMethod(owner, name string, params []DeclFactParam, ret string, pos core.SourcePos, pkg string) {
	if d == nil || owner == "" || name == "" {
		return
	}
	if pkg != "" && !strings.HasPrefix(owner, pkg+".") {
		owner = pkg + "." + owner
	}
	t := d.ensureType(owner, pos)
	for i := range t.Methods {
		if t.Methods[i].Name == name {
			return
		}
	}
	t.Methods = append(t.Methods, DeclFactFunc{
		Name: name, Params: params, Return: ret, Pos: pos, IsMethod: true,
	})
}

// recordTypeParam 记录泛型类型参数的约束接口，供 LSP 解析 T 的成员。
func (d *DeclFacts) recordTypeParam(owner, param, constraint, pkg string, pos core.SourcePos) {
	if d == nil || owner == "" || param == "" || constraint == "" {
		return
	}
	key := owner + "." + param
	if pkg != "" && !strings.HasPrefix(key, pkg+".") {
		key = pkg + "." + key
	}
	d.Constraints[key] = constraint
}
