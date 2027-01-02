# Form and dialog states

`browser_fill_form` reports `completed_fields` and `failed_field`; preserve
both on a partial failure. Use the specified field types for checkboxes, radio
groups, and comboboxes: a string for `textbox`, a boolean for `checkbox`,
`true` for `radio`, and a non-empty string array for `combobox`. Assert final state through the dedicated visible,
text, or value verification tools.

Arm a dialog through `browser_handle_dialog` before its trigger. Its terminal
status is `handled`, `expired`, or `failed`; no status is implied by the click
that was expected to trigger it.

A locator takes exactly one of these shapes, and any other combination fails validation:

- `{css}`
- `{role}`, optionally with `name` and `exact`
- `{label}`, optionally with `exact`
- `{placeholder}`, optionally with `exact`
- `{text}`, optionally with `exact`
- `{test_id}`

Target a named control as `{"role": "radio", "name": "Medium"}`, not `{"role": "radio", "text": "Medium"}`.
