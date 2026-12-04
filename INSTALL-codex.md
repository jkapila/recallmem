# Live test with Codex CLI

Manual steps for trying RecallMem with Codex on one machine. Nothing here edits files outside `~/.local`,
`~/.config` and `~/.codex/hooks.json`. Replace `<you>` with your home directory name, for example `/home/<you>`.

Requires a running engram server on `http://localhost:7437` and an OpenAI-compatible LLM endpoint.

## 1. Build the binary

```sh
cd /mnt/d/Programs/RecallMem
go build -o ~/.local/bin/recallmem .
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

## 3. Add the hooks to `~/.codex/hooks.json`

Codex reads `~/.codex/hooks.json`. Its top level is `{"hooks": {...}}`, and each event holds an array of groups.
Your file already has a `SessionStart` array (it runs the gentle-ai skill-registry refresh). **Append to that array.
Do not add a second `SessionStart` key:** JSON keeps only the last duplicate key, and your existing hook would stop running.

Add this element to the end of the existing `SessionStart` array:

```json
{
  "matcher": "startup|resume|clear",
  "hooks": [
    { "type": "command", "command": "/home/<you>/.local/bin/recallmem inject --agent codex", "timeout": 10 }
  ]
}
```

Your file has no `SessionEnd` key yet. Add this new key next to `SessionStart`:

```json
"SessionEnd": [
  {
    "hooks": [
      { "type": "command", "command": "/home/<you>/.local/bin/recallmem summarize --agent codex", "timeout": 5 }
    ]
  }
]
```

Use the absolute path in `command`. Hooks may not get the PATH from your shell.
Check the file is still valid JSON: `python3 -I -m json.tool ~/.codex/hooks.json > /dev/null`.

The `startup|resume|clear` matcher and the `timeout` in seconds follow the engram Codex plugin
(`~/.codex/plugins/cache/engram/engram/0.1.5/hooks/hooks.json`). That plugin also has its own `SessionStart`
and `SessionEnd` hooks. Expect two memory blocks at session start: one from engram and one from RecallMem.

## 4. Trust the hooks

Codex asks you to review and trust new hooks. Approve only the two `recallmem` commands.
The prompt wording and where Codex stores the trust hash are **not verified** here. Codex keeps the trust in
`~/.codex/config.toml`. Do not edit that file by hand.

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

1. Delete the two `recallmem` elements from the `SessionStart` array and the `SessionEnd` key from `~/.codex/hooks.json`.
   Check the JSON again.
2. Remove the binary: `rm ~/.local/bin/recallmem`.
3. Optional: remove the data with `rm -r ~/.config/recallmem ~/.local/state/recallmem`.
4. Codex may still hold a trust entry for the removed commands in `~/.codex/config.toml`. You can remove it there,
   or leave it. Codex does not run a hook that is no longer in `hooks.json`.
