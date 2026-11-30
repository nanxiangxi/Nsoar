import Lake
open Lake DSL

package nsoarVer where
  version := v!"0.1.0"

lean_lib NsoarVer where
  roots := #[`NsoarVer]

lean_exe nsoarDemo where
  root := `Main
