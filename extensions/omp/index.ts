// RECALLMEM_EXTENSION: installed by `recallmem hooks install`. Run the install again to update it.
import { execFileSync } from "node:child_process";

const RECALLMEM_BIN = "__RECALLMEM_BIN__";
const AGENT = "omp";

// hook runs one recallmem hook with the hook JSON on stdin and returns its stdout. It never throws.
function hook(sub: string, payload: Record<string, string>): string {
  try {
    return execFileSync(RECALLMEM_BIN, [sub, "--agent", AGENT], {
      input: JSON.stringify(payload),
      encoding: "utf8",
      timeout: sub === "inject" ? 10000 : 5000,
    });
  } catch {
    return "";
  }
}

export default function (pi: any) {
  const injected = new Set<string>();
  const payloadOf = (ctx: any): Record<string, string> => ({
    session_id: ctx.sessionManager.getSessionId(),
    cwd: ctx.sessionManager.getCwd(),
    transcript_path: ctx.sessionManager.getSessionFile() ?? "",
  });
  // Memory goes in once per session, as a message the model sees and the user does not.
  pi.on("before_agent_start", async (_event: any, ctx: any) => {
    const p = payloadOf(ctx);
    if (injected.has(p.session_id)) return;
    injected.add(p.session_id);
    const text = hook("inject", p).trim();
    if (!text) return;
    return { message: { customType: "recallmem", content: text, display: false } };
  });
  pi.on("turn_end", async (_event: any, ctx: any) => {
    hook("checkpoint", payloadOf(ctx));
  });
  pi.on("session_shutdown", async (_event: any, ctx: any) => {
    hook("summarize", payloadOf(ctx));
  });
}
