export interface InformationRequest {
  id: string;
  question: string;
  reason: string;
  response_kind: "text" | "document";
  response_text: string | null;
  document_id: string | null;
  revision: number;
  submitted_at: string | null;
}

export interface InformationResponse {
  caseId: string;
  requestId: string;
  revision: number;
  text: string | null;
  documentId: string | null;
  submit: boolean;
}
