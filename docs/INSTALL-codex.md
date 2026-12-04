# Live test with Codex CLI

Manual steps for trying RecallMem with Codex on one machine. Nothing here edits files outside `~/.local`,
`~/.config` and `~/.codex/hooks.json`. Replace `<you>` with your home directory name, for example `/home/<you>`.

Requires a running engram server on `http://localhost:7437` and an OpenAI-compatible LLM endpoint.

## 1. Build the binary

```sh
cd /mnt/d/Programs/RecallMem
go build -o ~/.local/bin/recallmem ./cmd/recallmem
```

Check that `~/.local/bin` is on your PATH in a plain shell: `command -v recallmem`.

## 2. Create the config

```sh
mkdir -p ~/.config/recallmem
cp config.example.toml ~/.config/recallmem/config.toml
```

Edit the file and keep one block only:

- Local llama.cpp server: the `[llm]` block with `base_url = "http://localhost:8080/v1"`. Uncomment it.
- OpenRouter: the other block. Set `model` to a model you have checked, and put the key in `OPENROUTER_API_KEY`
  in your shell. Note that this sends transcripts off the machine.

Then run `chmod 600 ~/.config/recallmem/config.toml` if you put an `api_key` in the file.

## 3. Add the hooks

Preview the change first, then install. Both commands use the absolute path of the binary:

```sh
recallmem hooks install --agent codex --dry-run
recallmem hooks install --agent codex
recallmem hooks status --agent codex
```

The installer keeps your existing `SessionStart` hook (the gentle-ai skill-registry refresh) and every other key.
It copies `~/.codex/hooks.json` to `~/.codex/hooks.json.recallmem.bak` first. Check that the file is still valid JSON:
`python3 -I -m json.tool ~/.codex/hooks.json > /dev/null`.

The install also prints a note about engram's own Codex plugin, which injects session-start context too. Until you set
`enabled = false` under `[plugins."engram@engram"]` in `~/.codex/config.toml`, you may see two memory blocks at session start.
RecallMem does not edit that file.

## 4. Trust the hooks

Run `codex` once in an interactive shell and accept the two `recallmem` hooks when Codex asks. Approve only those two commands.
Codex keeps the trust in `~/.codex/config.toml`. Do not edit that file by hand.

## 5. Run the test

1. Check the text that a session would get, for the project you will open in Codex:

   ```sh
   recallmem show --cwd /path/to/project
   ```

   Expect `## Last session` and `## Recent memory`. If it prints a message and nothing else, engram is down or
   the project has no memory yet.

2. Start a new Codex session in that project. Then check what was injected:

   ```sh
   cat ~/.local/state/recallmem/last-inject-codex.md
   ```

   It should match the output of step 1.

3. End the session. The summary is written in the background. Check the log and the state file:

   ```sh
   tail ~/.local/state/recallmem/summarize.log
   cat ~/.local/state/recallmem/done.json
   ```

4. Check that engram has the summary. This is a GET request and does not change anything:

   ```sh
   curl -s "http://localhost:7437/observations/recent?project=<project>&limit=20" | python3 -I -m json.tool | head -80
   ```

   Look for a row with `"type": "session_summary"` and the topic key `recallmem/session/<session id>`.
   The `project` value is what `recallmem show` used: the engram project name for that directory.

If the last-inject file is empty, engram had nothing or was down. If `summarize.log` has an error, the LLM
endpoint or engram failed; the session is not marked done, so the next session end tries again.

## 6. Remove it

1. Run `recallmem hooks uninstall --agent codex`. It removes only the two RecallMem entries.
2. Remove the binary: `rm ~/.local/bin/recallmem`.
3. Optional: remove the data with `rm -r ~/.config/recallmem ~/.local/state/recallmem`.
4. Codex may still hold a trust entry for the removed commands in `~/.codex/config.toml`. You can remove it there,
   or leave it. Codex does not run a hook that is no longer in `hooks.json`.
