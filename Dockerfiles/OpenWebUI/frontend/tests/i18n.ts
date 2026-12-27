import { beforeAll } from "vitest";
import i18n, { initI18n } from "$lib/i18n";

beforeAll(async () => {
  await initI18n("en-US");
});

export const context = new Map([["i18n", i18n]]);
