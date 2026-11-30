package main

// 规范化 AST dump：两侧输出同一格式，逐行 diff 即知解析结果差异。
// 格式：节点名单独一行；标量字段 "  Name=value"；子节点 "  Name:" + 递归；
// 子节点列表 "  Name[N]" + 递归；字符串列表 "  Name=[a,b]"；map "  Name{N}"。

import (
    "fmt"
    "os"
    "reflect"
    "sort"
    "strings"

    "Nsoar/lexer"
    "Nsoar/parser"
)

func isScalar(k reflect.Kind) bool {
    switch k {
    case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
        reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
        reflect.Float32, reflect.Float64, reflect.String:
        return true
    }
    return false
}

func dumpValue(v reflect.Value, ind string) {
    if !v.IsValid() {
        fmt.Printf("%s<nil>\n", ind)
        return
    }
    for v.Kind() == reflect.Interface || v.Kind() == reflect.Ptr {
        if v.IsNil() {
            fmt.Printf("%s<nil>\n", ind)
            return
        }
        v = v.Elem()
    }
    fmt.Printf("%s%s\n", ind, v.Type().Name())
}

func dump(v reflect.Value, ind string) {
    if !v.IsValid() {
        return
    }
    for v.Kind() == reflect.Interface || v.Kind() == reflect.Ptr {
        if v.IsNil() {
            return
        }
        v = v.Elem()
    }
    t := v.Type()
    fmt.Printf("%s%s\n", ind, t.Name())
    if v.Kind() != reflect.Struct {
        return
    }
    for i := 0; i < v.NumField(); i++ {
        f := t.Field(i)
        fv := v.Field(i)
        if f.Name == "ID" || f.Name == "Pos" || f.Name == "nodeBase" {
            continue
        }
        switch fv.Kind() {
        case reflect.Map:
            keys := fv.MapKeys()
            ss := make([]string, 0, len(keys))
            for _, k := range keys {
                ss = append(ss, fmt.Sprintf("%v", k.Interface()))
            }
            sort.Strings(ss)
            fmt.Printf("%s  %s{%d}\n", ind, f.Name, len(ss))
            for _, s := range ss {
                kv := fv.MapIndex(reflect.ValueOf(s).Convert(fv.Type().Key()))
                fmt.Printf("%s    %s:\n", ind, s)
                dump(kv, ind+"      ")
            }
        case reflect.Slice:
            if fv.Len() > 0 && isScalar(fv.Index(0).Kind()) {
                parts := make([]string, 0, fv.Len())
                for j := 0; j < fv.Len(); j++ {
                    parts = append(parts, fmt.Sprintf("%v", fv.Index(j).Interface()))
                }
                fmt.Printf("%s  %s=[%s]\n", ind, f.Name, strings.Join(parts, ","))
            } else {
                fmt.Printf("%s  %s[%d]\n", ind, f.Name, fv.Len())
                for j := 0; j < fv.Len(); j++ {
                    dump(fv.Index(j), ind+"    ")
                }
            }
        case reflect.Interface, reflect.Ptr:
            if fv.IsNil() {
                fmt.Printf("%s  %s=<nil>\n", ind, f.Name)
            } else {
                fmt.Printf("%s  %s:\n", ind, f.Name)
                dump(fv, ind+"    ")
            }
        case reflect.Struct:
            fmt.Printf("%s  %s:\n", ind, f.Name)
            dump(fv, ind+"    ")
        default:
            if fv.Kind() == reflect.Float64 || fv.Kind() == reflect.Float32 {
                fmt.Printf("%s  %s=%.6g\n", ind, f.Name, fv.Float())
            } else if fv.Kind() == reflect.String {
                fmt.Printf("%s  %s=%s\n", ind, f.Name, strings.ReplaceAll(fv.String(), "\x00", "\\0"))
            } else {
                fmt.Printf("%s  %s=%v\n", ind, f.Name, fv.Interface())
            }
        }
    }
}

func main() {
    src, _ := os.ReadFile(os.Args[1])
    toks := lexer.Tokenize(string(src), os.Args[1])
    prog, _ := parser.Parse(toks, os.Args[1])
    dump(reflect.ValueOf(prog), "")
}
