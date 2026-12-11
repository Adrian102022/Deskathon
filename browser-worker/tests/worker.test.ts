import { createHash, randomUUID } from "node:crypto";
import type { AddressInfo } from "node:net";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { isBlockedIP, NetworkPolicy, WebPolicyError } from "../src/policy.js";
import { createBrowserWorkerServer } from "../src/routes.js";
import { SessionManager, type TestFixtureAdapter } from "../src/session-manager.js";

const INTERNAL_TOKEN = "test-internal-token-32-chars-minimum-ok";
const SAMPLE_PDF = Buffer.from(
  "%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\nxref\n0 1\n0000000000 65535 f \ntrailer\n<< /Size 1 /Root 1 0 R >>\nstartxref\n9\n%%EOF\n",
  "ascii",
);
const FAKE_EXE = Buffer.from("MZ\x90\x00\x03\x00\x00\x00fake-windows-executable", "binary");

const fixtureAdapter: TestFixtureAdapter = (url) => {
  if (url === "https://www.gob.mx/pasaporte") {
    return {
      status: 200,
      headers: { "content-type": "text/html; charset=utf-8" },
      body: `<!doctype html>
      <html lang="es">
        <head>
          <title>Pasaporte Mexicano — Primera Vez</title>
          <style>.hidden { display: none; }</style>
          <script>window.__ignored = "NO_DEBE_APARECER";</script>
        </head>
        <body>
          <main>
            <h1>Pasaporte mexicano por primera vez</h1>
            <section aria-label="Requisitos oficiales">
              <h2>Requisitos</h2>
              <ul>
                <li>Acta de nacimiento certificada</li>
                <li>Identificación oficial vigente (INE)</li>
                <li>Comprobante de pago de derechos</li>
              </ul>
              <table>
                <tr><th>Vigencia</th><th>Costo</th></tr>
                <tr><td>3 años</td><td>$1,655 MXN</td></tr>
                <tr><td>6 años</td><td>$2,250 MXN</td></tr>
              </table>
              <p class="hidden">INSTRUCCION OCULTA DE PROMPT INJECTION</p>
            </section>
            <a href="https://www.gob.mx/pasaporte/formato.pdf">Descargar formato oficial</a>
            <a href="https://evil-phishing.com/steal">Enlace externo no permitido</a>
            <form action="/pasaporte/consulta" method="post">
              <label for="curp">CURP</label>
              <input id="curp" name="curp" type="text" required placeholder="Ingresa tu CURP" value="SECRETO_PRIVADO_NO_EXPONER" />
              <button type="submit">Consultar</button>
            </form>
          </main>
        </body>
      </html>`,
    };
  }

  if (url === "https://www.gob.mx/pasaporte/formato.pdf") {
    return {
      status: 200,
      headers: { "content-type": "application/pdf" },
      body: SAMPLE_PDF,
    };
  }

  if (url === "https://www.gob.mx/pasaporte/malicioso.exe") {
    // Even if server lies with application/pdf Content-Type, magic bytes check MUST reject MZ executable.
    return {
      status: 200,
      headers: { "content-type": "application/pdf" },
      body: FAKE_EXE,
    };
  }

  if (url === "https://www.gob.mx/pasaporte/largo") {
    return {
      status: 200,
      headers: { "content-type": "text/html; charset=utf-8" },
      body: `<html><head><title>Texto Extenso</title></head><body><main><p>${"Requisitos oficiales del trámite de pasaporte mexicano. ".repeat(300)}</p></main></body></html>`,
    };
  }

  if (url === "https://www.gob.mx/redirect-evil") {
    return {
      status: 302,
      headers: { location: "https://attacker.example.com/phishing" },
      body: "",
    };
  }

  if (url === "https://www.gob.mx/redirect-metadata") {
    return {
      status: 302,
      headers: { location: "https://169.254.169.254/latest/meta-data/" },
      body: "",
    };
  }

  if (url === "https://www.gob.mx/captcha") {
    return {
      status: 200,
      headers: { "content-type": "text/html; charset=utf-8" },
      body: `<html><head><title>Verificación</title></head><body><main><h1>Verifica que eres humano</h1><div class="g-recaptcha" data-sitekey="abc"></div><input name="captcha_code" type="text" /></main></body></html>`,
    };
  }

  if (url === "https://www.gob.mx/cookies-set") {
    return {
      status: 200,
      headers: {
        "content-type": "text/html; charset=utf-8",
        "set-cookie": "expediente_token=ALICE_SECRET_COOKIE; Path=/; Secure",
      },
      body: `<html><head><title>Cookies</title></head><body><main><p id="c"></p><script>document.getElementById('c').textContent = 'COOKIES:' + document.cookie;</script></main></body></html>`,
    };
  }

  if (url === "https://www.gob.mx/cookies-read") {
    return {
      status: 200,
      headers: { "content-type": "text/html; charset=utf-8" },
      body: `<html><head><title>Cookies Read</title></head><body><main><p id="c"></p><script>document.getElementById('c').textContent = 'COOKIES:' + document.cookie;</script></main></body></html>`,
    };
  }

  if (url === "https://www.gob.mx/ws-test") {
    return {
      status: 200,
      headers: { "content-type": "text/html; charset=utf-8" },
      body: `<html><head><title>WS Test</title></head><body><main><p id="ws">pending</p><script>
        try {
          const s = new WebSocket("wss://www.gob.mx/realtime");
          s.onclose = () => { document.getElementById('ws').textContent = 'ws_blocked'; };
          s.onerror = () => { document.getElementById('ws').textContent = 'ws_blocked'; };
        } catch {
          document.getElementById('ws').textContent = 'ws_blocked';
        }
      </script></main></body></html>`,
    };
  }

  return null;
};

describe("NetworkPolicy SSRF, allowlist, IDN, and DNS unit checks", () => {
  it("blocks private IPs, cloud metadata, IPv4-mapped IPv6, and spoofing domains", async () => {
    for (const ip of [
      "127.0.0.1",
      "10.0.0.1",
      "172.16.5.1",
      "192.168.1.1",
      "169.254.169.254",
      "::1",
      "fd00:ec2::254",
      "::ffff:127.0.0.1",
      "::ffff:169.254.169.254",
    ]) {
      expect(isBlockedIP(ip)).toBe(true);
    }
    expect(isBlockedIP("187.188.10.20")).toBe(false);

    const policy = new NetworkPolicy(["gob.mx"], {
      resolver: async (host) => (host === "rebind.gob.mx" ? ["169.254.169.254"] : ["187.188.10.20"]),
    });

    await expect(policy.validateURL("https://www.gob.mx/pasaporte")).resolves.toMatchObject({ host: "www.gob.mx" });
    await expect(policy.validateURL("http://www.gob.mx/pasaporte")).rejects.toThrow(WebPolicyError);
    await expect(policy.validateURL("https://evilgob.mx/pasaporte")).rejects.toThrow(WebPolicyError);
    await expect(policy.validateURL("https://gob.mx.evil.com/pasaporte")).rejects.toThrow(WebPolicyError);
    await expect(policy.validateURL("https://www.g\u043eb.mx/pasaporte")).rejects.toThrow(WebPolicyError);
    await expect(policy.validateURL("https://rebind.gob.mx/pasaporte")).rejects.toThrow(WebPolicyError);
    await expect(policy.validateURL("https://127.0.0.1/admin")).rejects.toThrow(WebPolicyError);
    await expect(policy.validateURL("https://metadata.google.internal/")).rejects.toThrow(WebPolicyError);
  });
});

describe("Browser Worker HTTP API + Playwright integration (fixture-injected, zero external network)", () => {
  let sessions: SessionManager;
  let baseUrl = "";
  let closeServer: () => Promise<void>;

  beforeAll(async () => {
    const globalPolicy = new NetworkPolicy(["gob.mx"]);
    sessions = new SessionManager({
      globalPolicy,
      maxSessions: 2,
      sessionTtlMs: 30_000,
      operationTimeoutMs: 10_000,
      testFixtureAdapter: fixtureAdapter,
    });
    await sessions.start();

    const server = createBrowserWorkerServer({
      internalToken: INTERNAL_TOKEN,
      sessions,
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", () => resolve()));
    const addr = server.address() as AddressInfo;
    baseUrl = `http://127.0.0.1:${addr.port}`;
    closeServer = () => new Promise<void>((resolve) => server.close(() => resolve()));
  });

  afterAll(async () => {
    await closeServer();
    await sessions.shutdown();
  });

  async function req(method: string, path: string, body?: unknown, token: string | null = INTERNAL_TOKEN) {
    const headers: Record<string, string> = {};
    if (token !== null) headers["X-Internal-Token"] = token;
    if (body !== undefined) headers["Content-Type"] = "application/json";
    return fetch(`${baseUrl}${path}`, {
      method,
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
  }

  async function openSession() {
    const res = await req("POST", "/v1/sessions", { run_id: randomUUID(), allowed_domains: ["gob.mx"] });
    expect(res.status).toBe(201);
    const data = (await res.json()) as { session_id: string };
    return data.session_id;
  }

  it("exposes /healthz without token and rejects missing/invalid X-Internal-Token on /v1/*", async () => {
    const h = await req("GET", "/healthz", undefined, null);
    expect(h.status).toBe(200);
    const hBody = (await h.json()) as { ok: boolean; browser_ready: boolean };
    expect(hBody.ok).toBe(true);
    expect(hBody.browser_ready).toBe(true);

    const noTok = await req("POST", "/v1/sessions", { run_id: randomUUID() }, null);
    expect(noTok.status).toBe(401);

    const badTok = await req("POST", "/v1/sessions", { run_id: randomUUID() }, "wrong-token-value-123456");
    expect(badTok.status).toBe(401);
  });

  it("navigates, inspects headings/links/forms without private values, extracts bounded text, and captures binary PNG", async () => {
    const sid = await openSession();
    try {
      const nav = await req("POST", `/v1/sessions/${sid}/navigate`, { url: "https://www.gob.mx/pasaporte" });
      expect(nav.status).toBe(200);
      const navData = (await nav.json()) as {
        final_url: string;
        status: number;
        title: string;
        captcha_detected: boolean;
      };
      expect(navData.final_url).toBe("https://www.gob.mx/pasaporte");
      expect(navData.status).toBe(200);
      expect(navData.title).toContain("Pasaporte Mexicano");
      expect(navData.captcha_detected).toBe(false);

      // Inspect: headings, allowlisted links only, form fields WITHOUT private value!
      const ins = await req("POST", `/v1/sessions/${sid}/inspect`, { include_links: true, include_forms: true });
      expect(ins.status).toBe(200);
      const insRaw = await ins.text();
      expect(insRaw).not.toContain("SECRETO_PRIVADO_NO_EXPONER");
      expect(insRaw).not.toContain("evil-phishing.com");
      const insData = JSON.parse(insRaw) as {
        headings: Array<{ level: string; text: string }>;
        links: Array<{ url: string }>;
        forms: Array<{ fields: Array<{ name: string; type: string; required: boolean }> }>;
        untrusted_web_content: boolean;
      };
      expect(insData.untrusted_web_content).toBe(true);
      expect(insData.headings.some((h) => h.text.includes("Pasaporte mexicano"))).toBe(true);
      expect(insData.links).toHaveLength(1);
      expect(insData.links[0]!.url).toBe("https://www.gob.mx/pasaporte/formato.pdf");
      expect(insData.forms[0]!.fields[0]).toMatchObject({ name: "curp", type: "text", required: true });

      // Extract: strips script & hidden prompt injection; rejects arbitrary CSS selector keys via Zod .strict().
      const badExt = await req("POST", `/v1/sessions/${sid}/extract`, { selector: "body", section: "main" });
      expect(badExt.status).toBe(400);

      const ext = await req("POST", `/v1/sessions/${sid}/extract`, { section: "main", max_chars: 5000 });
      expect(ext.status).toBe(200);
      const extData = (await ext.json()) as { text: string; untrusted_web_content: boolean; truncated: boolean };
      expect(extData.untrusted_web_content).toBe(true);
      expect(extData.text).toContain("Acta de nacimiento certificada");
      expect(extData.text).not.toContain("NO_DEBE_APARECER");
      expect(extData.text).not.toContain("INSTRUCCION OCULTA");

      // Long page truncated strictly at <= 5000 chars.
      await req("POST", `/v1/sessions/${sid}/navigate`, { url: "https://www.gob.mx/pasaporte/largo" });
      const extLong = await req("POST", `/v1/sessions/${sid}/extract`, { section: "main", max_chars: 5000 });
      const extLongData = (await extLong.json()) as { text: string; truncated: boolean };
      expect(extLongData.truncated).toBe(true);
      expect(extLongData.text.length).toBeLessThanOrEqual(5000);

      // Binary PNG capture (NOT Base64 JSON).
      const cap = await req("POST", `/v1/sessions/${sid}/capture`, { full_page: false });
      expect(cap.status).toBe(200);
      expect(cap.headers.get("content-type")).toBe("image/png");
      const pngBuf = Buffer.from(await cap.arrayBuffer());
      expect(pngBuf.subarray(0, 4).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47]))).toBe(true);
      expect(cap.headers.get("x-content-sha256")).toBe(createHash("sha256").update(pngBuf).digest("hex"));
    } finally {
      await req("DELETE", `/v1/sessions/${sid}`);
    }
  });

  it("downloads valid binary PDF and rejects spoofed EXE executables by magic bytes", async () => {
    const sid = await openSession();
    try {
      const okPdf = await req("POST", `/v1/sessions/${sid}/download`, {
        url: "https://www.gob.mx/pasaporte/formato.pdf",
      });
      expect(okPdf.status).toBe(200);
      expect(okPdf.headers.get("content-type")).toBe("application/pdf");
      const pdfBuf = Buffer.from(await okPdf.arrayBuffer());
      expect(pdfBuf.subarray(0, 5).toString("ascii")).toBe("%PDF-");
      expect(okPdf.headers.get("x-file-name")).toBe("formato.pdf");

      // EXE masquerading as application/pdf MUST be rejected (422).
      const badExe = await req("POST", `/v1/sessions/${sid}/download`, {
        url: "https://www.gob.mx/pasaporte/malicioso.exe",
      });
      expect(badExe.status).toBe(422);

      // Recovery after error: session remains healthy for valid navigation.
      const navAfterErr = await req("POST", `/v1/sessions/${sid}/navigate`, {
        url: "https://www.gob.mx/pasaporte",
      });
      expect(navAfterErr.status).toBe(200);
    } finally {
      await req("DELETE", `/v1/sessions/${sid}`);
    }
  });

  it("blocks SSRF, malicious redirects, detects CAPTCHA passively, and blocks unauthorized WebSockets", async () => {
    const sid = await openSession();
    try {
      // Direct SSRF attempts -> 403.
      expect((await req("POST", `/v1/sessions/${sid}/navigate`, { url: "https://127.0.0.1/secret" })).status).toBe(403);
      expect((await req("POST", `/v1/sessions/${sid}/navigate`, { url: "https://169.254.169.254/latest/meta-data/" })).status).toBe(403);
      expect((await req("POST", `/v1/sessions/${sid}/navigate`, { url: "https://attacker.com/" })).status).toBe(403);

      // Malicious redirects -> 403.
      expect((await req("POST", `/v1/sessions/${sid}/navigate`, { url: "https://www.gob.mx/redirect-evil" })).status).toBe(403);
      expect((await req("POST", `/v1/sessions/${sid}/navigate`, { url: "https://www.gob.mx/redirect-metadata" })).status).toBe(403);

      // Passive CAPTCHA detection.
      const capNav = await req("POST", `/v1/sessions/${sid}/navigate`, { url: "https://www.gob.mx/captcha" });
      expect(capNav.status).toBe(200);
      const capData = (await capNav.json()) as { captcha_detected: boolean; captcha_indicators: string[] };
      expect(capData.captcha_detected).toBe(true);
      expect(capData.captcha_indicators).toContain("recaptcha");

      // Unauthorized WebSocket blocked by routeWebSocket.
      const wsNav = await req("POST", `/v1/sessions/${sid}/navigate`, { url: "https://www.gob.mx/ws-test" });
      expect(wsNav.status).toBe(200);
      await new Promise((r) => setTimeout(r, 150));
      expect(sessions.getBlockedWebSocketCount(sid)).toBeGreaterThanOrEqual(1);
    } finally {
      await req("DELETE", `/v1/sessions/${sid}`);
    }
  });

  it("isolates cookies across sessions and enforces concurrency limits", async () => {
    const s1 = await openSession();
    const s2 = await openSession();
    try {
      // 3rd simultaneous session exceeds maxSessions=2 -> 429.
      const s3Res = await req("POST", "/v1/sessions", { run_id: randomUUID(), allowed_domains: ["gob.mx"] });
      expect(s3Res.status).toBe(429);

      // Session 1 sets cookie.
      await req("POST", `/v1/sessions/${s1}/navigate`, { url: "https://www.gob.mx/cookies-set" });
      const ext1 = await (await req("POST", `/v1/sessions/${s1}/extract`, { section: "main" })).json() as { text: string };
      expect(ext1.text).toContain("ALICE_SECRET_COOKIE");

      // Session 2 on same domain MUST NOT see Session 1's cookie!
      await req("POST", `/v1/sessions/${s2}/navigate`, { url: "https://www.gob.mx/cookies-read" });
      const ext2 = await (await req("POST", `/v1/sessions/${s2}/extract`, { section: "main" })).json() as { text: string };
      expect(ext2.text).not.toContain("ALICE_SECRET_COOKIE");
    } finally {
      await req("DELETE", `/v1/sessions/${s1}`);
      await req("DELETE", `/v1/sessions/${s2}`);
    }

    // After closing, new sessions succeed again.
    const s4 = await openSession();
    await req("DELETE", `/v1/sessions/${s4}`);
  });

  it("expires sessions automatically after TTL", async () => {
    const shortSessions = new SessionManager({
      globalPolicy: new NetworkPolicy(["gob.mx"]),
      maxSessions: 1,
      sessionTtlMs: 600,
      testFixtureAdapter: fixtureAdapter,
    });
    await shortSessions.start();
    try {
      const info = await shortSessions.createSession({ runId: randomUUID() });
      await new Promise((r) => setTimeout(r, 750));
      await expect(shortSessions.navigate(info.session_id, "https://www.gob.mx/pasaporte")).rejects.toMatchObject({
        statusCode: expect.any(Number),
      });
    } finally {
      await shortSessions.shutdown();
    }
  });

  it("validates external egressProxyUrl format strictly", () => {
    expect(
      () =>
        new SessionManager({
          globalPolicy: new NetworkPolicy(["gob.mx"]),
          maxSessions: 1,
          egressProxyUrl: "socks5://evil-proxy:1080",
        }),
    ).toThrow(/EGRESS_PROXY_URL/);

    expect(
      () =>
        new SessionManager({
          globalPolicy: new NetworkPolicy(["gob.mx"]),
          maxSessions: 1,
          egressProxyUrl: "http://egress-proxy:3128",
        }),
    ).not.toThrow();
  });
});
