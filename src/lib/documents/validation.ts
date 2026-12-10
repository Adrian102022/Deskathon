import { createHash } from "node:crypto";
import { BackendError } from "../supabase/errors.ts";

export const MAX_FILE_BYTES = 15_000_000;

const pngSignature = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
const pngEnd = Buffer.from([0, 0, 0, 0, 73, 69, 78, 68, 174, 66, 96, 130]);

export function validateFile(name: string, claimedType: string, bytes: Buffer) {
  const fileName = name.normalize("NFC").trim();
  if (!fileName || fileName.length > 180 || /[<>:"/\\|?*\u0000-\u001f\u007f]/u.test(fileName)) {
    throw new BackendError("El nombre del archivo no es válido.", 400);
  }
  if (bytes.length === 0 || bytes.length > MAX_FILE_BYTES) {
    throw new BackendError("Adjunta un archivo con contenido y de hasta 15 MB.", 413);
  }

  const extension = fileName.split(".").pop()?.toLowerCase();
  let mediaType: string | undefined;
  if (extension === "pdf" && /^%PDF-[12]\.\d/.test(bytes.toString("ascii", 0, 8))
    && /%%EOF[\r\n\t ]*$/.test(bytes.subarray(-1024).toString("latin1"))) {
    mediaType = "application/pdf";
  }
  if ((extension === "jpg" || extension === "jpeg")
    && bytes.length > 5 && bytes[0] === 255 && bytes[1] === 216 && bytes[2] === 255
    && bytes.at(-2) === 255 && bytes.at(-1) === 217) {
    mediaType = "image/jpeg";
  }
  if (extension === "png" && bytes.length >= 45 && bytes.subarray(0, 8).equals(pngSignature)
    && bytes.toString("ascii", 12, 16) === "IHDR" && bytes.subarray(-12).equals(pngEnd)) {
    mediaType = "image/png";
  }

  if (!mediaType || (claimedType && claimedType !== "application/octet-stream" && claimedType !== mediaType)) {
    throw new BackendError("El tipo y el contenido deben corresponder a un PDF, JPG o PNG.", 415);
  }

  return { fileName, mediaType, size: bytes.length, sha256: createHash("sha256").update(bytes).digest("hex") };
}

export async function readFileBody(request: Request) {
  const length = request.headers.get("content-length");
  if (length && Number(length) > MAX_FILE_BYTES) throw new BackendError("El archivo supera 15 MB.", 413);
  if (!request.body) throw new BackendError("Falta el archivo.", 400);

  const reader = request.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      total += value.byteLength;
      if (total > MAX_FILE_BYTES) {
        await reader.cancel().catch(() => undefined);
        throw new BackendError("El archivo supera 15 MB.", 413);
      }
      chunks.push(value);
    }
  } finally {
    reader.releaseLock();
  }
  return Buffer.concat(chunks, total);
}
