# Page-level network observations

`browser_network_requests` emits a compact index without bodies.
`browser_network_request` reads one index with `part=request|response|all` and
includes captured request/response bodies by default (`include_body=true`,
capped by `max_body_bytes` and a bounded in-memory buffer); it can report
`headers_pending` or `body_pending` while waiting up to `header_timeout_ms`, and
`body_unavailable_reason` when a body cannot be read or was evicted. A missing
index is `not_found`.

Page-level capture does not replace proxy traffic capture or replay. Use the
traffic plugin for durable proxy records and replay.
