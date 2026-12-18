---
name: pi-panel
description: >-
  Device lookup and control rules for pi-panel MCP. GPIO switches are identified
  by alias (no name field), Bluetooth switches by id, Mi Home BLE switches by
  id/did. Always call list_switches first to resolve the exact identifier, then
  get_switch or set_switch; never guess a device name or pin.
---

# pi-panel MCP

Use the connected pi-panel server's tools and their input schemas. The server
controls real hardware; do not assume a device or operation exists.

## Switches

- **Always call `list_switches` first** for any switch/device task, then match
  the user's words against the returned list. Never guess an alias, name, id,
  or pin before seeing the current list; if nothing matches, ask the user
  instead of acting on or reporting a wrong device.
- The three groups use different identifier fields. Before concluding a device
  is missing, look up the matching field for its group:
  - `switches[]` (GPIO): identified by `alias` and has **no `name` field**.
  - `bluetooth_switches[]`: identified by `id`; its `name` is a display label.
  - `xiaomi_switches[]`: identified by `id` (`did`); its `name` is a display label.
  A GPIO switch is found only through its `alias`, never by looking for a
  `name` field in `switches[]`.
- Use `get_switch` with the GPIO `alias` as the `name` value (or a BCM `pin`)
  to read a GPIO switch. Use `set_switch` with the same identifier and `on` to
  control it. `on` reflects the device's configured polarity; `level` is the
  physical GPIO level. Setting a switch cancels its existing temporary-off timer.
  GPIO pins without aliases are not listed.
- Use `set_switch_temporary` to turn a GPIO switch on for `minutes` (1–1440,
  default 10). Another temporary request replaces the existing timer.
- Use the device `id` from `bluetooth_switches` with `get_bluetooth_switch`
  to read its current state, or with `set_bluetooth_switch` and `on` to change
  it. Bluetooth `on: null` means unknown, and listed Bluetooth states are the
  last observed values. Controlling an air conditioner can affect advanced
  settings that cannot be read.
- Confirm ambiguous targets or potentially disruptive changes with the user.
  Report errors and unknown states rather than claiming the operation worked.

## Sensors and system

- Use `list_sensors` for configured DS18B20 sensors and discovered 1-Wire
  devices. Use `read_sensor` with `sensor` set to an ID, name, or 1-Wire
  address; omit it only when exactly one sensor is configured.
- Use `discover_sensors` to inspect currently readable 1-Wire devices.
- Use `get_system_status` for system health and bus status, and
  `get_system_time` for the host time and timezone.

## Power operations

Only request `reboot_system` or `shutdown_system` when the user explicitly
wants that action. The tool creates a five-minute, single-use confirmation
request; it does not immediately execute the action. Give the user the
returned `confirmation_path` relative to the panel URL and tell them to open
it in a browser, log in, and confirm with the `pi` user's sudo password. Never
ask for or pass the password through MCP. If verification fails or the request
expires, a new tool call is needed.

## Mi Home BLE Mesh switches

- `list_switches` returns `xiaomi_switches[]`: `{id(did), name, model, mac, on,
  controllable}`. `on` is the last state recorded by the panel (`null` when
  unknown), not a live read.
- Use `get_xiaomi_switch` with `id=<did>` for the recorded state, and
  `set_xiaomi_switch` with `id` + `on` to toggle.
- Commands are sent through the local BlueZ Mesh network. Typical errors:
  `小米蓝牙开关不可用` (no Mesh controller), `该设备缺少 Mesh 地址`
  (`controllable=false`). yutai plugs currently ignore standard Generic OnOff;
  GATT direct control is being added.
