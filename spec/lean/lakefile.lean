import Lake
open Lake DSL

package «harness2» where
  version := v!"0.1.0"

@[default_target]
lean_lib «Harness2» where
  roots := #[`Harness2]
