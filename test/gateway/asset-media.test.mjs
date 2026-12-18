// Opt-in compatibility test. Build wechat-mp-cli from this checkout, then run:
// WECHAT_MCP_TEST_CLI=/abs/wechat-mp-cli WECHAT_MCP_TEST_GATEWAY=/abs/cli2mcp-gateway \
//   node --test test/gateway/asset-media.test.mjs
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { resolve } from "node:path";
import test from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import { pathToFileURL } from "node:url";

const binary = process.env.WECHAT_MCP_TEST_CLI;
const gateway = process.env.WECHAT_MCP_TEST_GATEWAY;
const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=", "base64");
const wav = Buffer.from("524946462400000057415645666d74201000000001000100401f0000401f0000010008006461746100000000", "hex");
const fixtures = {
  image: [png, "image/png"],
  audio: [wav, "audio/wav"],
  video: [Buffer.from("video fixture"), "video/mp4"],
  metadata: [Buffer.from('{"video_url":"https://example.invalid/video"}'), "application/json"],
};

async function listen(listener) {
  const server = createServer(listener);
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });
  return server;
}

test("real CLI and Gateway carry opt-in image/audio blocks over loopback MCP", {
  skip: binary && gateway ? false : "set WECHAT_MCP_TEST_CLI and WECHAT_MCP_TEST_GATEWAY",
  timeout: 35_000,
}, async (t) => {
  const { withSession } = await import(pathToFileURL(resolve(gateway, "test/_aggregate-helpers.mjs")));
  const state = await mkdtemp(resolve(tmpdir(), "wechat-media-mcp-"));
  t.after(() => rm(state, { force: true, recursive: true }));
  const mock = await listen(async (req, res) => {
    if (req.url === "/cgi-bin/stable_token") {
      res.writeHead(200, { "Content-Type": "application/json" });
      return res.end('{"access_token":"synthetic-token","expires_in":7200}');
    }
    if (req.url?.split("?")[0] !== "/cgi-bin/material/get_material") return res.writeHead(404).end();
    let raw = "";
    for await (const chunk of req) raw += chunk;
    const [body, mime] = fixtures[JSON.parse(raw).media_id];
    res.writeHead(200, { "Content-Type": mime });
    res.end(body);
  });
  t.after(() => new Promise((done) => mock.close(done)));
  const portProbe = await listen();
  const port = portProbe.address().port;
  await new Promise((done) => portProbe.close(done));
  const config = resolve(state, "test.json"); // JSON is also valid YAML.
  const token = "synthetic-gateway-token";
  const workspace = resolve(state, "workspace");
  await mkdir(workspace);
  await writeFile(config, JSON.stringify({
    name: "wechat-media-integration",
    services: {
      wxmp: {
        adapter: "cli", command: resolve(binary), cwd: state,
        tool_mode: "triple", auto_json: true, timeout_ms: 5000, workspace: { path: workspace },
        env: {
          HOME: state, USERPROFILE: state, WECHAT_MP_CLI_SECRET_STORAGE: "encrypted-file",
          WECHAT_MP_CLI_APP_ID: "wx-test-only", WECHAT_MP_CLI_APP_SECRET: "synthetic-secret",
          WECHAT_MP_CLI_API_BASE: `http://127.0.0.1:${mock.address().port}`,
        },
      },
    },
    transport: { type: "http", host: "127.0.0.1", port, path: "/mcp" },
    auth: { mode: "bearer", token },
    naming: { auto_unwrap_single_service: true },
  }));
  const proc = spawn(process.execPath, [resolve(gateway, "src/server.mjs"), "serve", "--http", "--config", config], {
    cwd: state, env: { HOME: state, USERPROFILE: state, PORT: String(port), PATH: process.env.PATH },
    stdio: ["ignore", "ignore", "pipe"],
  });
  const exited = once(proc, "exit");
  let stderr = "";
  proc.stderr.setEncoding("utf8").on("data", (chunk) => { stderr += chunk; });
  t.after(async () => {
    proc.kill("SIGTERM");
    await Promise.race([exited, sleep(1000)]);
    if (proc.exitCode === null && proc.signalCode === null) proc.kill("SIGKILL");
  });

  const deadline = Date.now() + 12_000;
  for (;;) {
    try {
      if ((await fetch(`http://127.0.0.1:${port}/health`, { signal: AbortSignal.timeout(1000) })).ok) break;
    } catch { /* waiting for the isolated gateway */ }
    assert.ok(proc.exitCode === null && Date.now() < deadline, stderr);
    await sleep(100);
  }
  await withSession(port, { token }, async ({ listTools, callTool }) => {
    const tools = (await listTools()).tools;
    const runners = tools.filter((tool) => tool.name.endsWith("_run") && tool.inputSchema.properties?.responseMode);
    assert.equal(runners.length, 1, JSON.stringify(tools.map((tool) => tool.name)));
    const fetchMedia = async (name, mode, ...args) =>
      (await callTool(runners[0].name, { commandPath: ["asset", "get"], args: ["--media-id", name, ...args], responseMode: mode })).result;
    for (const kind of ["image", "audio"]) {
      const [expected, mimeType] = fixtures[kind];
      const native = await fetchMedia(kind, "mcp", `--mcp-${kind}`);
      assert.equal(native.isError, false);
      assert.deepEqual(native.content, [{ type: kind, mimeType, data: expected.toString("base64") }]);
      assert.equal(native.structuredContent.bytes, expected.length);
    }
    assert.equal((await fetchMedia("video", "mcp", "--mcp-audio")).isError, true);
    const metadata = await fetchMedia("metadata", "structured");
    assert.equal(metadata.structuredContent.data.ok, true);
    const file = resolve(workspace, "video.bin");
    const saved = await fetchMedia("video", "structured", "--output", file);
    assert.equal(saved.structuredContent.data.ok, true);
    assert.deepEqual(await readFile(file), fixtures.video[0]);
  });
});
