# mule-lsp

A language server for Mule 4 applications. This is a prototype.

We make it for coding agents such as Claude Code and GitHub Copilot CLI. We write Mule code through agents, but they often do not know the syntax and the special behaviour of Mule. This project is an experiment in how a tool can help them.

What we know from our tests so far:

- Navigation did not help. In Claude Code, text search answered the same questions in fewer steps.
- A hook delivers errors more reliably than a language server. This was true in both agents.
- Looking up the syntax of an element before writing it did help. With Claude Haiku, the schema errors disappeared in our test tasks.

The lookup is `mule_schema.py describe` in [mule-agent-skills](https://github.com/stn1slv/mule-agent-skills). We do not plan to bring it here: a version in Go would save an agent less than a second per task. New work for agents goes into mule-agent-skills, and this prototype stays as it is.

## What it does

Checks:

- XML that is not well-formed.
- A `config-ref` that names no global element.
- Common mistakes that Mule or MUnit refuses, such as `mediaType` on `set-payload`. The message names the right form.

In MUnit suites, the server does not check `config-ref`.

Navigation, also in MUnit suites:

- Go to the definition of a flow, a sub-flow or a global element.
- Find every `flow-ref` or `config-ref` that uses it.
- List the flows that call a flow, and the flows that it calls.
- List the flows and global elements of a file.
- Find a flow or a global element by a part of its name, in all applications of the workspace.

The server does not read dependency jars yet. When an application imports a file from a jar, all unknown `config-ref` names go into one warning, and definitions in the jar are not found.

## Build

You need Go 1.27.5 or newer.

```bash
make build
bin/mule-lsp check -project /path/to/application
```

`check` prints the findings as JSON. The exit code is 1 when there is an error.

## Try it in an agent

`make plugin` builds the server and copies it into the `plugin` folder. Then start your agent in a Mule project:

```bash
claude --plugin-dir /path/to/mule-lsp/plugin
copilot --plugin-dir /path/to/mule-lsp/plugin
```

## Rules

The rules come from [mule-agent-skills](https://github.com/stn1slv/mule-agent-skills). The port here must report the same file and line as `mule_lint.py` of v0.6.20. Later rules are not ported. This command compares both:

```bash
make parity SKILLS=/path/to/mule-agent-skills
```

## License

Apache 2.0
