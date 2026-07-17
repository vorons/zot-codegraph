# zot-codegraph

[CodeGraph](https://github.com/patriceckhart/codegraph) LLM tools for the zot agent.

## Features

- **9 LLM tools**: `codegraph_search`, `codegraph_explore`, `codegraph_impact`,
  `codegraph_node`, `codegraph_files`, `codegraph_callers`, `codegraph_callees`,
  `codegraph_affected`, `codegraph_sync`, `codegraph_status`
- **Auto-sync**: debounced `codegraph sync` triggered automatically after
  every `edit`, `write`, or `bash` tool call (2s debounce).
- **Auto-init**: if the `codegraph` database does not exist, it is
  automatically created via `codegraph init` on the first tool call or
  auto-sync — no manual setup step required.
- **Slash command**: `/codegraph [sync|status|files|reindex]`

## Requirements

- `codegraph` CLI binary installed and available in `PATH`.
- A codegraph-indexed project (auto-initialized if not present).

## Install

```bash
cd /path/to/zot-codegraph
zot ext install .
```

Or load for one session:

```bash
zot --ext /path/to/zot-codegraph
```

## Usage

The LLM will use the tools automatically. To invoke the slash command:

```
/codegraph status
/codegraph sync
```
