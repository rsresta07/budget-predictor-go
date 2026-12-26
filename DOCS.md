# DOCS.md: Backend Documentation Standard (`masanta-api`)

How to write and maintain `docs/` and `README.md` in this repository.

---

## 1. When to update docs

In the same change whenever you:

- add, rename or remove an endpoint, a request or response field, or a status code
- add a migration or change what a column means
- add or change an environment variable, a rate limit or a background job
- change a rule in `xlsx/`, `cashew/`, `bs/`, `notify/` or `nlp/`

---

## 2. File naming and location

- One file per topic: `docs/<kebab-case-name>.md`.
- Decisions and their reasons: `docs/adr/<number>-<name>.md`.
- Overview, environment variables, folder tree and the docs index: [README.md](./README.md).
- Rules for people and agents who change the code stay in `AGENTS.md`. Docs explain how things work; they do not repeat the rules.

---

## 3. Structure of a topic

```markdown
# <Topic> (Backend)

One or two sentences: what it does and where it lives.

## 1. Overview                      ASCII tree or short list of the parts
## 2. Database                      tables, what the columns mean, link to the migration
## 3. HTTP Endpoints                | Method | Path | Handler | Notes |
## 4. Workflows & Edge Cases        numbered steps, refusals, limits
## 5. Current Scope & Limitations   what is missing, approximate or surprising
## 6. Source Files Reference        links
```

Leave out a section that does not apply, and renumber.

---

## 4. Mandatory rules

1. **Ground truth only.** Check every path, handler, column, limit and variable in the code before writing it down. Never describe a plan as if it exists; say what is missing under Current Scope & Limitations.
2. **Relative links inside this repository**, never `file://` or a path on your computer. Link to the web and phone repositories by their GitHub address: they are separate repositories, so `../../masanta-ui` breaks on GitHub.
3. **Keep the index in step.** A new file gets a line in the docs table in [README.md](./README.md), and links to the matching web or phone doc when there is one.
4. **Short and scannable.** Tables and lists before paragraphs.
5. **Nothing private.** No real amounts, emails, tokens, keys or Cashew files in an example.

---

## 5. Checklist

- [ ] Every relative link opens an existing file.
- [ ] No `file://` and no absolute paths.
- [ ] Every endpoint in `main.go` and `cmd/notifications.go` is in exactly one topic's table.
- [ ] Every variable in `.env.example` is in `README.md`.
- [ ] `README.md` lists every file in `docs/`.
