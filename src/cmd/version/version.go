package version

import "Nsoar/module"

// Version Nsoar 编译器版本（唯一来源在 module.CompilerVersion，
// 因为 nsoar.mod 的版本校验也用它）。
const Version = module.CompilerVersion
