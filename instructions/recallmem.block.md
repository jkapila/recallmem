<!-- recallmem:begin v1 (managed by `recallmem init`; edit outside these lines) -->
## RecallMem memory
- Session start: read the injected RecallMem block. Trust `## Memory` over the brief, and the repo over both. No block? Run `recallmem show`.
- When the user states or confirms a durable fact, decision, number, price, date, name or rule change, end your reply with one line per item:
  `remember: [fact|decision|user] <key>: <value> #tag`   (reuse the key shown in ## Memory; the same key replaces the old value; `user` = about the user, all projects)
- When the user wraps up or asks for a handoff: `remember: [handoff] Resume with: <prompt> | Check first: <what>`
- If you cannot add it to a reply, run `recallmem save <kind> "<key>: <value>"`.
- Never put secrets in these lines. Do not save session summaries with engram/memory tools; RecallMem does that.
- For memory questions, setup, doctor or privacy, use the `recallmem` skill.
<!-- recallmem:end -->
