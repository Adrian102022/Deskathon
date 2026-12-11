import { lookup as dnsLookup } from "node:dns/promises";
import net from "node:net";

export const MAX_URL_LENGTH = 500;
export const MAX_REDIRECTS = 5;
export const MAX_DOWNLOAD_BYTES = 15_000_000;
export const MAX_EXTRACT_CHARS = 5000;

export type PolicyErrorCode =
  | "invalid_url"
  | "scheme_not_allowed"
  | "port_not_allowed"
  | "domain_not_allowed"
  | "idn_not_allowed"
  | "ssrf_blocked"
  | "too_many_redirects"
  | "dns_failed"
  | "websocket_blocked"
  | "download_rejected";

export class WebPolicyError extends Error {
  readonly code: PolicyErrorCode;
  readonly statusCode: number;

  constructor(code: PolicyErrorCode, message: string, statusCode = 403) {
    super(message);
    this.name = "WebPolicyError";
    this.code = code;
    this.statusCode = statusCode;
  }
}

export type DnsResolver = (hostname: string) => Promise<string[]>;

const defaultDnsResolver: DnsResolver = async (hostname: string) => {
  const results = await dnsLookup(hostname, { all: true, verbatim: true });
  return results.map((r) => r.address);
};

const BLOCKED_EXACT_HOSTS = new Set([
  "localhost",
  "metadata.google.internal",
  "metadata.goog",
  "instance-data",
]);

const BLOCKED_HOST_SUFFIXES = [
  ".localhost",
  ".local",
  ".internal",
  ".home.arpa",
  ".localdomain",
];

function isBlockedHostname(lowerHost: string): boolean {
  if (BLOCKED_EXACT_HOSTS.has(lowerHost)) return true;
  return BLOCKED_HOST_SUFFIXES.some((suffix) => lowerHost.endsWith(suffix));
}

function parseIPv4(ip: string): [number, number, number, number] | null {
  const parts = ip.split(".");
  if (parts.length !== 4) return null;
  const nums: number[] = [];
  for (const part of parts) {
    if (!/^\d+$/.test(part)) return null;
    const n = Number(part);
    if (!Number.isInteger(n) || n < 0 || n > 255) return null;
    nums.push(n);
  }
  return [nums[0]!, nums[1]!, nums[2]!, nums[3]!];
}

function unmapIPv4FromIPv6(ip: string): string {
  const lower = ip.toLowerCase();
  // ::ffff:127.0.0.1
  if (lower.startsWith("::ffff:")) {
    const rest = lower.slice(7);
    if (net.isIPv4(rest)) return rest;
    // ::ffff:7f00:1 hex form
    const hexParts = rest.split(":");
    if (hexParts.length === 2) {
      const hi = parseInt(hexParts[0]!, 16);
      const lo = parseInt(hexParts[1]!, 16);
      if (!Number.isNaN(hi) && !Number.isNaN(lo)) {
        return `${(hi >> 8) & 0xff}.${hi & 0xff}.${(lo >> 8) & 0xff}.${lo & 0xff}`;
      }
    }
  }
  return lower;
}

/**
 * Blocks loopback, RFC1918 private networks, CGNAT (100.64.0.0/10), link-local & cloud metadata
 * (169.254.0.0/16, fd00:ec2::254), IPv4-mapped IPv6 private addresses, unspecified, multicast, and doc ranges.
 */
export function isBlockedIP(rawIP: string): boolean {
  const cleaned = rawIP.trim().replace(/^\[|\]$/g, "").split("%")[0] ?? "";
  if (!cleaned) return true;
  const ip = unmapIPv4FromIPv6(cleaned);

  const v4 = parseIPv4(ip);
  if (v4) {
    const [a, b, c] = v4;
    if (a === 0) return true; // 0.0.0.0/8
    if (a === 10) return true; // 10.0.0.0/8
    if (a === 127) return true; // 127.0.0.0/8 loopback
    if (a === 100 && b >= 64 && b <= 127) return true; // 100.64.0.0/10 CGNAT
    if (a === 169 && b === 254) return true; // 169.254.0.0/16 link-local + AWS/GCP/Azure metadata
    if (a === 172 && b >= 16 && b <= 31) return true; // 172.16.0.0/12
    if (a === 192 && b === 168) return true; // 192.168.0.0/16
    if (a === 192 && b === 0 && c === 2) return true; // TEST-NET-1
    if (a === 198 && (b === 18 || b === 19)) return true; // benchmark
    if (a === 198 && b === 51 && c === 100) return true; // TEST-NET-2
    if (a === 203 && b === 0 && c === 113) return true; // TEST-NET-3
    if (a >= 224) return true; // multicast + reserved + broadcast
    return false;
  }

  if (net.isIPv6(ip)) {
    const lower = ip.toLowerCase();
    if (lower === "::" || lower === "::1" || lower === "0:0:0:0:0:0:0:1" || lower === "0:0:0:0:0:0:0:0") {
      return true;
    }
    const firstHextet = parseInt(lower.split(":")[0] || "0", 16);
    if (Number.isNaN(firstHextet)) return true;
    // fc00::/7 (Unique Local Addresses, includes fd00:ec2::254 AWS IPv6 metadata)
    if ((firstHextet & 0xfe00) === 0xfc00) return true;
    // fe80::/10 (Link-local)
    if ((firstHextet & 0xffc0) === 0xfe80) return true;
    // ff00::/8 (Multicast)
    if ((firstHextet & 0xff00) === 0xff00) return true;
    // 2001:db8::/32 (Documentation)
    if (lower.startsWith("2001:db8:") || lower.startsWith("2001:0db8:")) return true;
    return false;
  }

  return true;
}

/**
 * Canonicalizes an ASCII hostname and rejects non-ASCII homographs, punycode (xn--),
 * raw IP literals, localhost, internal TLDs, and malformed labels.
 */
export function normalizeDomain(raw: string): string {
  const trimmed = raw.trim().replace(/^\*\./, "").replace(/\.$/, "");
  if (!trimmed || trimmed.length > 253) {
    throw new WebPolicyError("invalid_url", "Dominio inválido.", 400);
  }
  for (let i = 0; i < trimmed.length; i++) {
    const code = trimmed.charCodeAt(i);
    if (code > 127 || code <= 32) {
      throw new WebPolicyError("idn_not_allowed", "Dominio internacionalizado u homógrafo no permitido.", 403);
    }
  }
  const lower = trimmed.toLowerCase();
  if (/[\\/@%:?#[\]]/.test(lower)) {
    throw new WebPolicyError("invalid_url", "Caracteres no válidos en el dominio.", 400);
  }
  if (net.isIP(lower) !== 0) {
    throw new WebPolicyError("ssrf_blocked", "No se permiten direcciones IP literales.", 403);
  }
  if (isBlockedHostname(lower)) {
    throw new WebPolicyError("ssrf_blocked", "Host interno o de metadatos bloqueado.", 403);
  }

  const labels = lower.split(".");
  if (labels.length < 2) {
    throw new WebPolicyError("invalid_url", "Dominio incompleto.", 400);
  }
  for (const label of labels) {
    if (!label || label.length > 63 || label.startsWith("-") || label.endsWith("-")) {
      throw new WebPolicyError("invalid_url", "Etiqueta de dominio inválida.", 400);
    }
    if (label.startsWith("xn--")) {
      throw new WebPolicyError("idn_not_allowed", "Dominios punycode (xn--) no permitidos.", 403);
    }
    if (!/^[a-z0-9-]+$/.test(label)) {
      throw new WebPolicyError("invalid_url", "Caracteres no permitidos en el dominio.", 400);
    }
  }
  return lower;
}

export interface ValidatedTarget {
  raw: string;
  url: URL;
  host: string;
  port: number;
  resolvedIPs: string[];
}

export class NetworkPolicy {
  readonly allowedDomains: readonly string[];
  private readonly allowedPorts: ReadonlySet<number>;
  private readonly resolver: DnsResolver;

  constructor(
    allowedDomains: string[],
    opts?: { allowedPorts?: number[]; resolver?: DnsResolver },
  ) {
    if (!allowedDomains.length) {
      throw new WebPolicyError("invalid_url", "Se requiere al menos un dominio permitido.", 400);
    }
    const deduped = new Set<string>();
    for (const raw of allowedDomains) {
      deduped.add(normalizeDomain(raw));
    }
    this.allowedDomains = [...deduped];
    this.allowedPorts = new Set(opts?.allowedPorts?.length ? opts.allowedPorts : [443]);
    this.resolver = opts?.resolver ?? defaultDnsResolver;
  }

  isDomainAllowed(hostname: string): boolean {
    try {
      const norm = normalizeDomain(hostname);
      return this.allowedDomains.some(
        (allowed) => norm === allowed || norm.endsWith(`.${allowed}`),
      );
    } catch {
      return false;
    }
  }

  /**
   * Intersects requested domains with this policy's allowlist; throws if caller tries to widen it.
   */
  intersectDomains(requested?: string[]): string[] {
    if (!requested || requested.length === 0) {
      return [...this.allowedDomains];
    }
    const out = new Set<string>();
    for (const raw of requested) {
      const norm = normalizeDomain(raw);
      if (!this.isDomainAllowed(norm)) {
        throw new WebPolicyError(
          "domain_not_allowed",
          `El dominio ${norm} está fuera de la lista autorizada.`,
          403,
        );
      }
      out.add(norm);
    }
    return [...out];
  }

  /**
   * Validates HTTPS scheme, length, no userinfo, allowed port (443), no raw IPs,
   * IDN/homograph check, and strict domain allowlist.
   */
  validateURLSyntax(rawUrl: string): Omit<ValidatedTarget, "resolvedIPs"> {
    const trimmed = rawUrl.trim();
    if (!trimmed || trimmed.length > MAX_URL_LENGTH || /[\x00-\x1f\x7f]/.test(trimmed)) {
      throw new WebPolicyError("invalid_url", "URL inválida o demasiado larga.", 400);
    }
    let parsed: URL;
    try {
      parsed = new URL(trimmed);
    } catch {
      throw new WebPolicyError("invalid_url", "URL mal formada.", 400);
    }
    if (parsed.protocol !== "https:") {
      throw new WebPolicyError("scheme_not_allowed", `Esquema no permitido: ${parsed.protocol}`, 403);
    }
    if (parsed.username || parsed.password) {
      throw new WebPolicyError("invalid_url", "No se permiten credenciales en la URL.", 400);
    }
    const port = parsed.port ? Number(parsed.port) : 443;
    if (!Number.isInteger(port) || !this.allowedPorts.has(port)) {
      throw new WebPolicyError("port_not_allowed", `Puerto no autorizado: ${port}`, 403);
    }
    const rawHost = parsed.hostname.replace(/^\[|\]$/g, "");
    if (net.isIP(rawHost) !== 0) {
      if (isBlockedIP(rawHost)) {
        throw new WebPolicyError("ssrf_blocked", "Dirección IP privada o reservada bloqueada.", 403);
      }
      throw new WebPolicyError("domain_not_allowed", "No se permiten IPs literales.", 403);
    }

    const host = normalizeDomain(rawHost);
    if (!this.isDomainAllowed(host)) {
      throw new WebPolicyError("domain_not_allowed", `Dominio no autorizado: ${host}`, 403);
    }

    return { raw: parsed.toString(), url: parsed, host, port };
  }

  /**
   * Resolves DNS and guarantees EVERY returned IP is public and non-private (anti-SSRF).
   */
  async resolveAndValidateHost(hostname: string): Promise<string[]> {
    const host = normalizeDomain(hostname);
    if (!this.isDomainAllowed(host)) {
      throw new WebPolicyError("domain_not_allowed", `Dominio no autorizado: ${host}`, 403);
    }
    let ips: string[];
    try {
      ips = await this.resolver(host);
    } catch {
      throw new WebPolicyError("dns_failed", `Error resolviendo DNS para ${host}.`, 502);
    }
    if (!ips.length) {
      throw new WebPolicyError("dns_failed", `Sin registros DNS para ${host}.`, 502);
    }
    for (const ip of ips) {
      if (isBlockedIP(ip)) {
        throw new WebPolicyError(
          "ssrf_blocked",
          `El dominio ${host} resolvió a una dirección IP bloqueada (${ip}).`,
          403,
        );
      }
    }
    return ips;
  }

  async validateURL(rawUrl: string): Promise<ValidatedTarget> {
    const base = this.validateURLSyntax(rawUrl);
    const resolvedIPs = await this.resolveAndValidateHost(base.host);
    return { ...base, resolvedIPs };
  }
}

export type AllowedDownloadMediaType = "application/pdf" | "image/png" | "image/jpeg";

/**
 * Validates downloaded file bytes strictly by magic bytes (never trusting Content-Type alone).
 * Rejects executables (MZ/ELF/Mach-O), HTML, scripts, and unsupported formats.
 */
export function detectAllowedMagicBytes(data: Buffer): AllowedDownloadMediaType | null {
  if (data.length === 0 || data.length > MAX_DOWNLOAD_BYTES) {
    return null;
  }
  // PDF: "%PDF-"
  if (data.length >= 5 && data.subarray(0, 5).toString("ascii") === "%PDF-") {
    return "application/pdf";
  }
  // PNG: 89 50 4E 47 0D 0A 1A 0A
  if (
    data.length >= 8 &&
    data[0] === 0x89 &&
    data[1] === 0x50 &&
    data[2] === 0x4e &&
    data[3] === 0x47 &&
    data[4] === 0x0d &&
    data[5] === 0x0a &&
    data[6] === 0x1a &&
    data[7] === 0x0a
  ) {
    return "image/png";
  }
  // JPEG: FF D8 FF
  if (data.length >= 3 && data[0] === 0xff && data[1] === 0xd8 && data[2] === 0xff) {
    return "image/jpeg";
  }
  return null;
}

export function sanitizeFileName(rawName: string, mediaType: AllowedDownloadMediaType): string {
  const ext = mediaType === "application/pdf" ? ".pdf" : mediaType === "image/png" ? ".png" : ".jpg";
  const base = rawName
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9._-]+/g, "-")
    .replace(/^[._-]+|[._-]+$/g, "");
  if (!base) return `documento${ext}`;
  const clean = base.endsWith(ext) ? base : `${base}${ext}`;
  return clean.length > 120 ? `${clean.slice(0, 120 - ext.length)}${ext}` : clean;
}
