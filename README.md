<p align="center">
  <img src="assets/banner.png" alt="mule-lsp: experimental language server for Mule 4" width="800">
</p>

> **Experiment: a language server for Mule 4.** For real work, use [mule-agent-skills](https://github.com/stn1slv/mule-agent-skills).

mule-lsp is an experiment for mule-agent-skills. Coding agents such as Claude Code and GitHub Copilot CLI often do not know the syntax and the special behaviour of Mule. We built this server to learn whether the Language Server Protocol helps them more than the skills, scripts and hooks of mule-agent-skills.

## Use mule-agent-skills

Install it in Claude Code:

```bash
claude plugin marketplace add stn1slv/mule-agent-skills
claude plugin install mule-agent-skills@mule-agent-skills
```

Or in GitHub Copilot CLI:

```bash
copilot plugin marketplace add stn1slv/mule-agent-skills
copilot plugin install mule-agent-skills@mule-agent-skills
```

Its [README](https://github.com/stn1slv/mule-agent-skills#install) lists the requirements and the steps for other agents.

| | mule-agent-skills | mule-lsp |
|---|---|---|
| Status | developed, with releases | experiment, no releases |
| Knowledge of Mule for the agent | skills for flows, MUnit, DataWeave and projects | none |
| Checks | the static lint, Maven validation and MUnit | three rules of that lint: `xml`, `config-ref`, `schema` |
| Findings after an edit | a hook | diagnostics of the language server |
| Syntax of an element | `mule_schema.py describe` | no |
| Go to definition, references, calls between flows | no | yes |

You do not need both: the lint of mule-agent-skills already has the three rules of this server.

## What we learned

These conclusions come from small internal tests. The detailed data is not published.

- Navigation did not help. In Claude Code, text search answered the same questions in fewer steps.
- A hook delivers errors more reliably than a language server. This was true in both agents.
- Looking up the syntax of an element before writing it did help. With Claude Haiku, the schema errors disappeared in our test tasks.

So the lookup, `mule_schema.py describe`, is in mule-agent-skills. We do not plan to bring it here: a version in Go would save an agent less than a second per task. New rules and other work for agents go into mule-agent-skills. This repository stays as a record of the experiment and gets only small fixes.

## What it does

Checks:

- XML that is not well-formed.
- A `config-ref` that names no global element.
- Common mistakes that Mule or MUnit refuses, such as `mediaType` on `set-payload`. The message names the right form.

In MUnit suites, the server does not check `config-ref`.

The server checks an application again when one of its files is opened, changed, saved or closed. It also does so when a file changes on disk, for example after `git checkout`, but only if the client reports such changes. Claude Code 2.1.358 ignores the request to report them.

Navigation, also in MUnit suites:

- Go to the definition of a flow, a sub-flow or a global element.
- Find the places that use it: `flow-ref`, `config-ref`, `tlsContext`, `objectStore`, `cachingStrategy-ref`, a shared `error-handler`, the `flowRef` of an API autodiscovery, a `flow-ref` of an `apikit:flow-mapping`, `munit:enable-flow-source`, the `flow` of a `munit-tools:then-call` and the `requesterConfig` of a `wsc:http-transport-configuration`.
- List the flows that call a flow, and the flows that it calls.
- List the flows and global elements of a file.
- Find a flow or a global element by a part of its name, in all applications of the workspace.

A flow name inside DataWeave, such as `lookup('orders', payload)`, is not found. So an empty list of references does not prove that nothing uses a flow.

The server does not read dependency jars yet. When an application imports a file from a jar, all unknown `config-ref` names go into one warning, and definitions in the jar are not found.

## Build

You need Go 1.27.5 or newer.

```bash
make build
bin/mule-lsp check -project /path/to/application
```

`check` prints the findings as JSON. The exit code is 1 when there is an error.

## Try it in an agent

This is only for trying the experiment. For real work, install [mule-agent-skills](#use-mule-agent-skills).

`make plugin` builds the server and copies it into the `plugin` folder. Then start your agent in a Mule project:

```bash
claude --plugin-dir /path/to/mule-lsp/plugin
copilot --plugin-dir /path/to/mule-lsp/plugin
```

## Rules

The rules come from [mule-agent-skills](https://github.com/stn1slv/mule-agent-skills). The port here must report the same file and line as `mule_lint.py` of v0.7.1. Its other rules are not ported. This command compares both:

```bash
make parity SKILLS=/path/to/mule-agent-skills
```

CI runs it with v0.7.1.

## Trademarks

This is a community project. It is not affiliated with, endorsed by or supported by MuleSoft or Salesforce. Mule, MuleSoft, DataWeave, MUnit and Anypoint are trademarks of their respective owners.

## License

Apache 2.0
