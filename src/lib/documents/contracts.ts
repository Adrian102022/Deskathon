import type { Document } from "../../types/documents";

export interface DocumentReader {
  extractText(document: Document, content: Uint8Array): Promise<string>;
}

export interface DocumentGenerator<Input> {
  generate(input: Input): Promise<{ readonly content: Uint8Array; readonly mediaType: string }>;
}
