import assert from "node:assert/strict";
import { test } from "node:test";
import { MAX_FILE_BYTES, readFileBody, validateFile } from "../src/lib/documents/validation.ts";

const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Wl2nUsAAAAASUVORK5CYII=", "base64");
const pdf = Buffer.from("%PDF-1.7\nbody\n%%EOF\n");

test("file validation identifies allowed content and calculates stable metadata", () => {
  const file = validateFile("  constancia.PNG  ", "application/octet-stream", png);
  assert.equal(file.fileName, "constancia.PNG");
  assert.equal(file.mediaType, "image/png");
  assert.equal(file.size, png.length);
  assert.match(file.sha256, /^[a-f0-9]{64}$/);
  assert.equal(validateFile("acuse.pdf", "application/pdf", pdf).mediaType, "application/pdf");
  assert.equal(validateFile("foto.jpg", "", Buffer.from([255,216,255,1,255,217])).mediaType, "image/jpeg");
});

test("file validation rejects forged formats, truncation, unsafe names and oversized content", () => {
  assert.throws(() => validateFile("constancia.png", "application/pdf", png), { status: 415 });
  assert.throws(() => validateFile("constancia.png", "image/png", Buffer.from("archivo CSV")), { status: 415 });
  assert.throws(() => validateFile("constancia.png", "image/png", png.subarray(0, 45)), { status: 415 });
  assert.throws(() => validateFile("carta.pdf", "application/pdf", Buffer.from("%PDF-1.7\nmissing trailer")), { status: 415 });
  assert.throws(() => validateFile("../constancia.png", "image/png", png), { status: 400 });
  assert.throws(() => validateFile("constancia.png", "image/png", Buffer.alloc(0)), { status: 413 });
  assert.throws(() => validateFile("constancia.png", "image/png", Buffer.alloc(MAX_FILE_BYTES + 1)), { status: 413 });
});

test("upload body has a byte limit even without a Content-Length header", async () => {
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(new Uint8Array(MAX_FILE_BYTES));
      controller.enqueue(new Uint8Array([0]));
      controller.close();
    },
  });
  const request = new Request("http://localhost/upload", { method: "POST", body, duplex: "half" } as RequestInit);
  await assert.rejects(readFileBody(request), { status: 413 });

  const valid = new Request("http://localhost/upload", { method: "POST", body: new Uint8Array(png) });
  assert.deepEqual(await readFileBody(valid), png);
});
