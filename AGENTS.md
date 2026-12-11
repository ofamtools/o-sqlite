# o-sqlite

Read the hub rules at `~/hub/AGENTS.md` and
[the o-sqlite design](docs/designs/o-sqlite-design.html) before changing code.

## Constitutional laws

1. **Complete transparency.** Expose every concept as inspectable data. Every
   record value is an editable Property in the same schema and presenter, including
   settings. Never add hidden fields, omission flags, or hidden behavior.
2. **Enable possibilities.** Expose capabilities and keep reads open.
3. **One system, instances as data.** Go owns engines, reusable traits and
   renderers, atomic verbs, and I/O adapters. Define schemas, layouts, bindings,
   themes, settings, and compositions in data. Built-in and user data use the
   same pipeline. Use one ViewNode renderer per surface and the shared modal
   container, with layout traits for focus, scrolling, and overlays.
4. **Stop and document.** If a design appears to require a restriction or an
   exception, stop development, document the issue, and wait for the owner to
   correct the misunderstanding.

## Repository boundaries

- Keep values pure. SQLite I/O belongs in the engine. Share values and behavior
  between the TUI and web surfaces. Use ochazuke for TUI conventions and oden
  for CLI dispatch.
- Reuse and configure before adding code. Declare interactions and appearance
  in data, with opt-out settings for UI changes. Keep all colour literals in
  theme data.
- Name Go files for their domain and keep each non-test file under 1,000 lines.
- Use Matomeru lanes and linked dossiers. Implement changes in isolated
  worktrees under the coordinator's review.
- Run local Go checks serially with GOWORK=off GOFLAGS=-trimpath through
  `~/bin/heavy`. Scale verification to the change and check gofmt.
