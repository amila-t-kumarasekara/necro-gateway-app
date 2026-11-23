# Design — Dashboard
`html/template` pages + embedded static assets, vanilla JS (EventSource for the séance, a schema→form generator for the tester). REST API in `internal/web/api.go`; mutating routes require the bearer token when keys are configured. Service views never include credentials.
