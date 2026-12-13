# Writing a scenario

A scenario is a YAML file anywhere under `tests/scenarios/`, for example `tests/scenarios/network/bond/scenario.yaml`.
The coverage report (`make inventory-coverage`) reads only one field of it, `covers:`, which lists the elements of the feature inventory that the scenario exercises.
The rest of the file describes the scenario itself, and its format is up to the people who write and run the scenarios.

Each entry of `covers:` is an ID from `tests/inventory/inventory.yaml` or a pattern of IDs.
In a pattern, `*` stands for any sequence of characters, dots included, and `?` for any one character.
All other characters match themselves, so the brackets in `interfaces[]` need no escaping.

```yaml
covers:
  # One element: a field of the v1alpha1 machine configuration.
  - config.v1alpha1.machine.network.interfaces[].bond.mode
  # Every field of a configuration document.
  - config.BondConfig.*
  # An API method, a talosctl command with all its flags, a resource and a controller.
  - api.machine.MachineService.Reboot
  - talosctl.reboot*
  - resource.LinkStatuses.net.talos.dev
  - controller.network.LinkStatusController
```

An element counts as covered when at least one entry of one scenario matches its ID.
The report also lists entries that match no element, which usually means a typo or an element that was renamed or removed.

This directory holds only this description and no scenario files, so it does not change the coverage report.
