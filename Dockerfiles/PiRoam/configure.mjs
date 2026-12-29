import {
  existsSync,
  mkdirSync,
  readFileSync,
  renameSync,
  writeFileSync,
} from "node:fs";
import { anthropicProvider } from "@earendil-works/pi-ai/providers/anthropic";
import { openaiProvider } from "@earendil-works/pi-ai/providers/openai";
import { openrouterProvider } from "@earendil-works/pi-ai/providers/openrouter";

const config = `${process.env.HOME}/.config/pi/server/default`;
const file = `${config}/models.json`;
const baseUrl = process.env.AIGATEWAY_BASE_URL.replace(/\/$/, "");
const key = "/run/gateway-key";

// Without a session default, provider IDs determine which model Roam picks.
const sessionModel = {
  provider: { thing: "pi.providers.compatible:aigateway" },
  model: process.env.PI_ROAM_MODEL,
  thinking: "medium",
};
const kinds = { "pi.sessions.defaults": { value: { model: sessionModel } } };
mkdirSync(config, { recursive: true });
writeFileSync(`${config}/pi.json`, JSON.stringify({ kinds }), { mode: 0o600 });

// Use Pi's capabilities for known models, but only the gateway decides which IDs to offer.
const known = new Map();
for (const provider of [
  openaiProvider(),
  anthropicProvider(),
  openrouterProvider(),
]) {
  for (const model of provider.getModels()) {
    known.set(`${provider.id}/${model.id}`, model);
  }
}

function supportsChat({ id, architecture }) {
  if (typeof id !== "string" || !id || id.endsWith(":batch")) return false;
  if (architecture?.output_modalities)
    return architecture.output_modalities.includes("text");
  // Bifrost omits modalities on direct providers.
  return !/^(openai|gemini)\/.*(embedding|moderation|transcribe|whisper|tts|realtime|gpt-live|gpt-image)/.test(
    id,
  );
}

function chatModel({
  id,
  architecture,
  supported_parameters,
  context_length,
  max_output_tokens,
  pricing,
}) {
  const pi = known.get(id) ?? known.get(id.replace(/-\d{4}-\d{2}-\d{2}$/, ""));
  const responses = id.startsWith("openai/") && !/audio|search-api/.test(id);
  // The gateway quotes per token, Pi displays per million. Routers use -1 for variable prices.
  const rate = (price) => (price > 0 ? price * 1_000_000 : 0);
  return {
    id,
    api: responses ? "openai-responses" : "openai-completions",
    reasoning: pi?.reasoning ?? supported_parameters?.includes("reasoning"),
    thinkingLevelMap: pi?.thinkingLevelMap,
    input:
      pi?.input ??
      (architecture?.input_modalities?.includes("image")
        ? ["text", "image"]
        : ["text"]),
    contextWindow: context_length || pi?.contextWindow,
    maxTokens: max_output_tokens || pi?.maxTokens,
    cost: pricing && {
      input: rate(pricing.prompt),
      output: rate(pricing.completion),
      cacheRead: rate(pricing.input_cache_read),
      cacheWrite: rate(pricing.input_cache_write),
    },
    // A chat-only model may reject a request carrying Roam's agent tools.
    samplingParams:
      supported_parameters && !supported_parameters.includes("tools")
        ? { tools: null }
        : undefined,
  };
}

async function discover() {
  const response = await fetch(`${baseUrl}/models`, {
    headers: { Authorization: `Bearer ${readFileSync(key, "utf8")}` },
    signal: AbortSignal.timeout(10000),
  });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  const { data } = await response.json();
  // A duplicate model ID makes Roam reject the entire provider.
  const models = new Map();
  for (const entry of data) {
    if (supportsChat(entry)) models.set(entry.id, chatModel(entry));
  }
  if (!models.size) throw new Error("empty catalog");
  return [...models.values()];
}

let models;
try {
  models = await discover();
} catch (error) {
  console.warn("Pi Roam gateway discovery failed:", error.message);
  if (
    existsSync(file) &&
    JSON.parse(readFileSync(file, "utf8")).providers.aigateway?.baseUrl ===
      baseUrl
  ) {
    console.warn("Keeping the previous gateway catalog.");
    process.exit(0);
  }
  models = [chatModel({ id: sessionModel.model })];
}

const providers = {
  aigateway: { baseUrl, apiKey: `!cat ${key}`, models },
  anthropic: { apiKey: "!cat /run/claude-token" },
};
// Roam watches this file. Replace it in one step, including during a live refresh.
writeFileSync(`${file}.tmp`, JSON.stringify({ providers }), { mode: 0o600 });
renameSync(`${file}.tmp`, file);
console.log(`Pi Roam loaded ${models.length} gateway chat models.`);
