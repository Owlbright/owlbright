// Some models put their reasoning inline as <think>...</think> instead of a
// separate field. Split it out so it renders in the collapsible block.
export function splitThink(content: string, reasoning = ""): { thinking: string; answer: string; open: boolean } {
  const start = content.indexOf("<think>");
  if (start === -1) return { thinking: reasoning, answer: content, open: false };
  const end = content.indexOf("</think>", start);
  const before = content.slice(0, start);
  if (end === -1) {
    // still thinking
    return { thinking: (reasoning + content.slice(start + 7)).trim(), answer: before, open: true };
  }
  return {
    thinking: (reasoning + content.slice(start + 7, end)).trim(),
    answer: (before + content.slice(end + 8)).trimStart(),
    open: false,
  };
}
