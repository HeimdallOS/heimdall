<!-- SPDX-License-Identifier: Apache-2.0 -->
# Feature inventory

`inventory.yaml` lists the user-facing surface of the operating system, extracted from the source tree by `make inventory`.
Every element has a stable ID, so that test scenarios in `tests/scenarios/` can name the elements they exercise in their `covers:` field, and `make inventory-coverage` can report which elements no scenario covers.
The `inventory` workflow regenerates the file on every pull request and reports when the committed copy is out of date.

## Categories and IDs

| Category | ID | Extracted from |
|---|---|---|
| `config_document` | `config.<kind>`, `config.v1alpha1` for the legacy document | the roots of `pkg/machinery/config/schemas/config.schema.json`, checked against the `registry.Register` calls in `pkg/machinery/config/types` |
| `config_field` | `config.<kind>.<path>`, such as `config.v1alpha1.machine.network.interfaces[].bond.mode` | the Go types of the documents, walked by their `yaml` tags; `[]` marks a list item and `{}` a map value |
| `api_service`, `api_method` | `api.<proto package>.<service>[.<method>]` | `api/**/*.proto`, without `api/vendor` |
| `talosctl_command`, `talosctl_flag` | `talosctl.<command path>`, `talosctl.<command path>.--<flag>` | the cobra command tree of talosctl; a command lists only the flags it defines, not the ones it inherits |
| `resource` | `resource.<type>` | `resources.All()` in `pkg/machinery/resources` |
| `nodeapi_resource` | `nodeapi.<plural>`, such as `nodeapi.upgrades` | the `resource*` constants declaring handwritten resources in `internal/app/nodeapi`; generated COSI resources remain in `resource` |
| `controller` | `controller.<name>` | the controllers registered in `internal/app/machined/pkg/runtime/v1alpha2/v1alpha2_controller.go` |
| `kernel_arg` | `kernel.<parameter>` | the `KernelParam*` constants in `pkg/machinery/constants` |

Each element also carries a human-readable name, the source file and line that defines it, and the first paragraph of its doc comment where there is one.
Fields hidden from the generated documentation (`docgen:nodoc`) are listed with `undocumented: true`, and deprecated elements with `deprecated: true`, because existing machine configurations still use them.

## Known limits

- A controller whose name is computed at run time, such as the generic merge controllers, gets a name derived from its constructor, for example `controller.network.LinkMergeController`. Controllers registered several times with different arguments appear once, with `instances`.
- A talosctl command points to the function it runs; a command without one points to the `Use:` field of its definition.
- Line numbers change with unrelated edits, so the file goes out of date often; regenerate it with `make inventory`.
