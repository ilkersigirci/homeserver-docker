import { readFileSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const read = (path) => JSON.parse(readFileSync(path, "utf8"));

for (const locale of readdirSync(import.meta.dirname, {
  withFileTypes: true,
})) {
  if (!locale.isDirectory()) continue;
  const file = join(locale.name, "translation.json");
  const target = join("src/lib/i18n/locales", file);
  const upstream = read(target);
  const additions = read(join(import.meta.dirname, file));
  for (const key of Object.keys(additions)) {
    if (upstream[key]) throw new Error(`${file} already translates "${key}"`);
  }
  writeFileSync(target, JSON.stringify({ ...upstream, ...additions }));
}
