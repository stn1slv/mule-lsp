# mule-lsp

A language server for Mule 4 applications. It is a prototype, made first for coding agents such as Claude Code and GitHub Copilot CLI.

## What it does

- Reports broken XML in the files of `src/main/mule`.
- Reports a `config-ref` that names no global element.
- Finds the definition of a flow, a sub-flow or a global element.
- Finds every `flow-ref` or `config-ref` that uses it, also in MUnit suites.

It does not follow imports from dependency jars yet. In an application with such an import, all unknown names go into one warning.

## Build

You need Go 1.27.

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

The rules come from [mule-agent-skills](https://github.com/stn1slv/mule-agent-skills). A new rule is measured and released there first. The port here must report the same file and line. This command compares both:

```bash
make parity SKILLS=/path/to/mule-agent-skills
```

## License

Apache 2.0
