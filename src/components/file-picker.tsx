"use client";

import { FileText, Upload, X } from "lucide-react";
import { useId, useRef, useState } from "react";

const maxSize = 15_000_000;
const formats = {
  documents: { accept: ".pdf,.jpg,.jpeg,.png", extension: /\.(pdf|jpe?g|png)$/i },
  pdf: { accept: ".pdf", extension: /\.pdf$/i },
};

function sizeLabel(bytes: number) {
  if (bytes < 1_000) return `${bytes} B`;
  const unit = bytes >= 1_000_000 ? 1_000_000 : 1_000;
  const value = new Intl.NumberFormat("es-MX", { maximumFractionDigits: 1 }).format(bytes / unit);
  return `${value} ${unit === 1_000_000 ? "MB" : "KB"}`;
}

function fileKey(file: File) {
  return `${file.name}:${file.size}:${file.lastModified}`;
}

export function FilePicker({
  title,
  hint,
  format = "documents",
  onFilesChange,
  initialFiles = [],
  disabled,
}: Readonly<{
  title: string;
  hint: string;
  format?: keyof typeof formats;
  onFilesChange?: (files: readonly File[]) => void;
  initialFiles?: readonly File[];
  disabled?: boolean;
}>) {
  const id = useId();
  const input = useRef<HTMLInputElement>(null);
  const chooseButton = useRef<HTMLButtonElement>(null);
  const [files, setFiles] = useState<ReadonlyArray<{ id: string; file: File }>>(
    () => initialFiles.map((file) => ({ id: fileKey(file), file })),
  );
  const [error, setError] = useState("");
  const multiple = format === "documents";
  const { accept, extension } = formats[format];

  function selectFiles(selection: FileList | null) {
    if (disabled || !selection?.length) return;
    if (!multiple && selection.length > 1) {
      setError("Selecciona un solo PDF.");
      return;
    }
    const next = new Map((multiple ? files : []).map((entry) => [entry.id, entry]));
    const problems: string[] = [];
    for (const file of selection) {
      if (!extension.test(file.name)) {
        problems.push(`${file.name}: elige ${multiple ? "un PDF, JPG o PNG" : "un PDF"}.`);
      } else if (file.size === 0 || file.size > maxSize) {
        problems.push(`${file.name}: elige un archivo con contenido de hasta 15 MB.`);
      } else {
        const key = fileKey(file);
        next.set(key, { id: key, file });
      }
    }
    if (multiple || next.size) {
      setFiles([...next.values()]);
      onFilesChange?.([...next.values()].map(({ file }) => file));
    }
    setError(problems.join(" "));
  }

  return (
    <div>
      <div
        className="flex flex-col items-start gap-3 rounded-xl border border-dashed border-outline bg-tint/70 p-4 sm:flex-row sm:items-center"
        onDragOver={(event) => event.preventDefault()}
        onDrop={(event) => {
          event.preventDefault();
          selectFiles(event.dataTransfer.files);
        }}
      >
        <span className="grid size-10 shrink-0 place-items-center rounded-xl border border-divider bg-panel text-primary">
          <Upload size={18} aria-hidden="true" />
        </span>
        <div className="min-w-0 flex-1">
          <p id={`${id}-title`} className="text-sm font-semibold text-ink">
            {title}
          </p>
          <p id={`${id}-hint`} className="text-xs text-muted sm:text-sm">
            {hint}
          </p>
        </div>
        <input
          ref={input}
          type="file"
          accept={accept}
          multiple={multiple}
          hidden
          onChange={({ currentTarget }) => {
            selectFiles(currentTarget.files);
            currentTarget.value = "";
          }}
        />
        <button
          ref={chooseButton}
          type="button"
          className="button button-secondary w-full sm:w-auto"
          aria-describedby={`${id}-title ${id}-hint`}
          onClick={() => input.current?.click()}
        >
          {multiple ? "Elegir archivos" : "Seleccionar PDF"}
        </button>
      </div>
      {error && (
        <p role="alert" className="mt-2 wrap-anywhere rounded-xl border border-error/25 bg-error-soft p-3 text-sm font-medium text-error">
          {error}
        </p>
      )}
      {files.length > 0 && (
        <ul aria-label="Archivos seleccionados" className="mt-3 flex flex-wrap gap-2">
          {files.map(({ id, file: { name, size } }) => (
            <li
              key={id}
              className="inline-flex max-w-full items-center gap-2 rounded-xl border border-divider bg-tint pl-3 text-sm"
            >
              <FileText size={16} className="shrink-0 text-primary" aria-hidden="true" />
              <span className="min-w-0 wrap-anywhere text-ink">{name}</span>
              <span className="shrink-0 font-mono text-xs tabular-nums text-muted">{sizeLabel(size)}</span>
              <button
                type="button"
                className="button button-quiet w-11 shrink-0 px-0"
                aria-label={`Quitar ${name}`}
                onClick={() => {
                  const remaining = files.filter((entry) => entry.id !== id);
                  setFiles(remaining);
                  onFilesChange?.(remaining.map(({ file }) => file));
                  chooseButton.current?.focus();
                }}
              >
                <X size={16} aria-hidden="true" />
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
