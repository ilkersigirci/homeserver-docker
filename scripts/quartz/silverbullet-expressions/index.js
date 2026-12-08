export const manifest = {
  name: "silverbullet-expressions",
  category: "transformer",
};

function expressionEnd(source, start) {
  // Skip quoted strings, Lua long strings (including query[[...]]), and comments
  // so braces inside them cannot close an expression.
  const tokens =
    /(?:--)?\[(=*)\[[\s\S]*?\]\1\]|--[^\r\n]*|"(?:\\[\s\S]|[^"\\])*"|'(?:\\[\s\S]|[^'\\])*'|[{}]/g;
  const nextExpression = /[ \t]*\r?\n[ \t]*\$\{/y;
  tokens.lastIndex = start + 2;
  let depth = 1;
  for (const token of source.matchAll(tokens)) {
    if (token[0] === "{") depth++;
    if (token[0] !== "}") continue;
    depth--;
    if (depth !== 0) continue;
    const end = token.index + 1;
    // Consecutive declarations belong to the same Markdown paragraph.
    nextExpression.lastIndex = end;
    if (!nextExpression.test(source)) return end;
  }
}

function expressionBlocks() {
  return (tree, file) => {
    const source = file.toString();
    const blocks = tree.children;
    for (let i = 0; i < blocks.length; i++) {
      const node = blocks[i];
      if (node.type !== "paragraph" || !node.position) continue;
      const { start } = node.position;
      if (!source.startsWith("${", start.offset)) continue;
      const end = expressionEnd(source, start.offset);
      if (end === undefined) continue;

      // A blank line inside a query can split it across Markdown blocks.
      let last = i;
      while (last + 1 < blocks.length && blocks[last].position.end.offset < end)
        last++;
      const blockEnd = blocks[last].position.end;
      if (source.slice(end, blockEnd.offset).trim()) continue;
      blocks.splice(i, last - i + 1, {
        type: "code",
        value: source.slice(start.offset, end),
        position: { start, end: blockEnd },
      });
    }
  };
}

export default function SilverBulletExpressions() {
  return {
    name: "SilverBulletExpressions",
    markdownPlugins: () => [expressionBlocks],
  };
}
