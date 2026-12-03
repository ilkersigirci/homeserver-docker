import { setTimeout as sleep } from "node:timers/promises";

const [container, issuer] = process.argv.slice(2);
const callback = `http://${container}:8080/oidc/callback`;
const discovery = `${issuer}/.well-known/openid-configuration`;
const restart = `http://docker-socket-proxy-write:2375/containers/${container}/restart`;

function request(url, method = "GET") {
  return fetch(url, {
    method,
    redirect: "error",
    signal: AbortSignal.timeout(30_000),
  });
}

async function readyToRestart() {
  try {
    const response = await request(discovery);
    const metadata = await response.json();
    const endpoints = [
      metadata.authorization_endpoint,
      metadata.token_endpoint,
      metadata.jwks_uri,
    ];
    if (
      !response.ok ||
      metadata.issuer !== issuer ||
      !endpoints.every((url) => typeof url === "string" && url.length > 0)
    ) {
      return false;
    }
    // The operator may have stopped or restarted Headscale during discovery.
    return (await request(callback, "HEAD")).status === 404;
  } catch {
    return false;
  }
}

let retryAfter = 0;
while (true) {
  try {
    // Headscale registers this GET route only in OIDC mode. HEAD returns 404 in CLI fallback.
    const { status } = await request(callback, "HEAD");
    if (status === 405) {
      retryAfter = 0;
    } else if (
      status === 404 &&
      Date.now() >= retryAfter &&
      (await readyToRestart())
    ) {
      // Keep serving nodes if discovery succeeds here but still fails at Headscale startup.
      retryAfter = Date.now() + 15 * 60_000;
      const response = await request(restart, "POST");
      if (!response.ok) {
        throw new Error(`Docker restart returned HTTP ${response.status}`);
      }
      console.info("Restarted Headscale after Pocket ID discovery recovered");
    }
  } catch (error) {
    console.error("Headscale OIDC recovery check failed", error.message);
  }
  await sleep(30_000);
}
