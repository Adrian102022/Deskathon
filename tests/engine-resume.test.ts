import assert from "node:assert/strict";
import test from "node:test";

import {
  createSingleFlightRunner,
  engineBaseUrlFromEnv,
  executeRetryCaseResume,
  executeSaveInformationWithResume,
  resumeCaseInEngine,
} from "../src/lib/engine/resume.ts";

const CASE_ID = "07d03e36-a40a-464c-b18c-e4c42d830116";

test("saveInformation submits and automatically resumes Go with user JWT", async () => {
  let resumeCalls = 0;
  let capturedAuth = "";
  let capturedUrl = "";

  const fakeFetch: typeof fetch = async (input, init) => {
    resumeCalls++;
    capturedUrl = String(input);
    capturedAuth = new Headers(init?.headers).get("Authorization") ?? "";
    return new Response(JSON.stringify({ status: "planning" }), { status: 202 });
  };

  const result = await executeSaveInformationWithResume(CASE_ID, true, {
    saveRpc: async () => ({ revision: 1 }),
    getAccessToken: async () => "user-jwt-token-abc",
    resumeEngine: (id, token) =>
      resumeCaseInEngine({
        engineUrl: "http://127.0.0.1:8080",
        caseId: id,
        accessToken: token,
        fetchImpl: fakeFetch,
      }),
  });

  assert.deepEqual(result, { revision: 1 });
  assert.equal(resumeCalls, 1);
  assert.equal(capturedUrl, `http://127.0.0.1:8080/v1/cases/${CASE_ID}/resume`);
  assert.equal(capturedAuth, "Bearer user-jwt-token-abc");
});

test("saveInformation draft (submit === false) saves without calling Go resume", async () => {
  let resumeCalls = 0;

  const result = await executeSaveInformationWithResume(CASE_ID, false, {
    saveRpc: async () => ({ revision: 1 }),
    getAccessToken: async () => {
      throw new Error("should not read token for drafts");
    },
    resumeEngine: async () => {
      resumeCalls++;
      return { resumed: true, pending: false };
    },
  });

  assert.deepEqual(result, { revision: 1 });
  assert.equal(resumeCalls, 0);
});

test("saveInformation preserves saved answer when Go backend is unavailable", async () => {
  const failingFetch: typeof fetch = async () => {
    throw new Error("ECONNREFUSED");
  };

  const result = await executeSaveInformationWithResume(CASE_ID, true, {
    saveRpc: async () => ({ revision: 1 }),
    getAccessToken: async () => "user-jwt-token-abc",
    resumeEngine: (id, token) =>
      resumeCaseInEngine({
        engineUrl: "http://127.0.0.1:8080",
        caseId: id,
        accessToken: token,
        fetchImpl: failingFetch,
      }),
  });

  assert.equal("revision" in result, true);
  if ("revision" in result) {
    assert.equal(result.revision, 1);
    assert.equal(result.resumePending, true);
    assert.match(result.notice ?? "", /guardada/i);
    assert.match(result.notice ?? "", /pendiente/i);
  }
});

test("resumeCaseInEngine is idempotent on 200 OK and never falls back without user JWT", async () => {
  let fetchCalls = 0;
  const okFetch: typeof fetch = async () => {
    fetchCalls++;
    return new Response("{}", { status: 200 });
  };

  const noToken = await resumeCaseInEngine({
    engineUrl: "http://127.0.0.1:8080",
    caseId: CASE_ID,
    accessToken: null,
    fetchImpl: okFetch,
  });
  assert.equal(noToken.resumed, false);
  assert.equal(noToken.reason, "missing_token");
  assert.equal(fetchCalls, 0);

  const alreadyResumed = await resumeCaseInEngine({
    engineUrl: "http://127.0.0.1:8080",
    caseId: CASE_ID,
    accessToken: "valid-user-jwt",
    fetchImpl: okFetch,
  });
  assert.equal(alreadyResumed.resumed, true);
  assert.equal(alreadyResumed.statusCode, 200);
  assert.equal(fetchCalls, 1);

  assert.equal(engineBaseUrlFromEnv({ EXPEDIA_ENGINE_URL: "http://127.0.0.1:8080/" }), "http://127.0.0.1:8080");
  assert.equal(engineBaseUrlFromEnv({ EXPEDIA_ENGINE_URL: "ftp://invalid" }), "");
});

test("retryCaseResume handles Go offline then succeeds once Go recovers without re-saving answer", async () => {
  let saveCalls = 0;
  let goOnline = false;
  let resumeCalls = 0;

  const dynamicFetch: typeof fetch = async (_input, init) => {
    resumeCalls++;
    assert.equal(new Headers(init?.headers).get("Authorization"), "Bearer user-jwt-retry");
    if (!goOnline) {
      throw new Error("ECONNREFUSED");
    }
    return new Response(JSON.stringify({ status: "planning" }), { status: 202 });
  };

  // 1. Initial submit while Go is offline -> saves answer once, marks resumePending.
  const initial = await executeSaveInformationWithResume(CASE_ID, true, {
    saveRpc: async () => {
      saveCalls++;
      return { revision: 1 };
    },
    getAccessToken: async () => "user-jwt-retry",
    resumeEngine: (id, token) =>
      resumeCaseInEngine({
        engineUrl: "http://127.0.0.1:8080",
        caseId: id,
        accessToken: token,
        fetchImpl: dynamicFetch,
      }),
  });
  assert.equal("revision" in initial && initial.resumePending, true);
  assert.equal(saveCalls, 1);

  // 2. First retry while Go is still offline -> returns error, does NOT call saveRpc again.
  const retryOffline = await executeRetryCaseResume(CASE_ID, {
    getAccessToken: async () => "user-jwt-retry",
    resumeEngine: (id, token) =>
      resumeCaseInEngine({
        engineUrl: "http://127.0.0.1:8080",
        caseId: id,
        accessToken: token,
        fetchImpl: dynamicFetch,
      }),
  });
  assert.equal(retryOffline.resumed, false);
  assert.equal(saveCalls, 1);

  // 3. Go recovers -> retry succeeds, still only 1 saveRpc total.
  goOnline = true;
  const retryOnline = await executeRetryCaseResume(CASE_ID, {
    getAccessToken: async () => "user-jwt-retry",
    resumeEngine: (id, token) =>
      resumeCaseInEngine({
        engineUrl: "http://127.0.0.1:8080",
        caseId: id,
        accessToken: token,
        fetchImpl: dynamicFetch,
      }),
  });
  assert.deepEqual(retryOnline, { resumed: true });
  assert.equal(saveCalls, 1);
  assert.equal(resumeCalls, 3);
});

test("single-flight guard blocks double-click duplicate concurrent resume requests", async () => {
  let calls = 0;
  const runOnce = createSingleFlightRunner(async () => {
    calls++;
    await new Promise((resolve) => setTimeout(resolve, 40));
    return { resumed: true as const };
  });

  const [first, second] = await Promise.all([runOnce(), runOnce()]);
  assert.deepEqual(first, { resumed: true });
  assert.equal(second, null);
  assert.equal(calls, 1);
});
