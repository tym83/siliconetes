# One line per ResourceSlice of the driver: generation, device count, counter sets and device taints.
.items[] | select(.spec.driver == "gpu.siliconetes.io")
| [.metadata.name,
   "generation=\(.spec.pool.generation)",
   "devices=\(.spec.devices // [] | length)",
   "counterSets=\(.spec.sharedCounters // [] | length)",
   "taints=\([.spec.devices[0].taints[]? | .key + "=" + .value + ":" + .effect] | join(",") | if . == "" then "-" else . end)"]
| join("  ")
