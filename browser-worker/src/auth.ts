import { timingSafeEqual } from "node:crypto";
import type { IncomingMessage } from "node:http";

const INTERNAL_TOKEN_HEADER = "x-internal-token";

/**
 * Verifies the shared internal authentication token using constant-time comparison
 * to prevent timing side-channel attacks.
 */
export function verifyInternalToken(req: IncomingMessage, expectedToken: string): boolean {
  if (!expectedToken || expectedToken.length < 16) {
    return false;
  }
  const rawHeader = req.headers[INTERNAL_TOKEN_HEADER];
  const candidate = Array.isArray(rawHeader) ? rawHeader[0] : rawHeader;
  if (!candidate || typeof candidate !== "string") {
    return false;
  }

  const a = Buffer.from(candidate, "utf8");
  const b = Buffer.from(expectedToken, "utf8");
  if (a.length !== b.length) {
    // Perform dummy comparison of equal length to avoid leaking expected length timing.
    timingSafeEqual(b, b);
    return false;
  }
  return timingSafeEqual(a, b);
}
