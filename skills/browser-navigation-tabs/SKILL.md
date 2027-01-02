---
name: browser-navigation-tabs
description: Navigate browser pages, manage tabs and popups, and wait for observable page state.
---

# Browser Navigation and Tabs

Use this Skill for navigation, history, tabs, popups, and observable waiting. It deliberately treats a page ID as an opaque stable identity rather than a DOM index or the browser's selected tab.

1. Start with `browser_tabs` and `action: "list"`; choose a returned `page_id` explicitly. `action` is always required: `list`, `new` (optional `url`), `select` or `close` (both require `page_id`). If none is suitable, create or navigate a page only through the contract tools.
2. Before `browser_navigate`, verify that the destination is an HTTP or HTTPS URL with a host. Hosted navigation is separately approved by Desktop policy; do not attempt to substitute a redirect, `file:`, `data:`, or `javascript:` URL.
3. For an action that may open a popup, set `follow_new_tab` on the triggering click, then call `browser_tabs` with `action: "list"` again. The returned page ID—not its numerical tab position—identifies the popup. A new tab is not automatically the parent or main page.
4. `browser_wait_for` requires at least one condition: `locator` (with optional `state`: `attached`, `detached`, `visible`, `hidden`), `text`, `text_gone`, or `time` in seconds. `timeout_ms` alone is rejected. It has no load-state condition; set `wait_until` (`commit`, `domcontentloaded`, `load`, `networkidle`) on `browser_navigate` instead. Do not use a `time` delay as success evidence. After `browser_close`, list the tabs again before choosing another page.

On failure, retain the attempted URL, the stable page ID, phase, and returned error code. Do not silently retry the same navigation, fall back to a different URL, or use a new tab to bypass a rejected navigation. See [tab and navigation details](references/tool-contract.md) when a popup or wait result is ambiguous.
