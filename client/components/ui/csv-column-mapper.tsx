"use client";

import React, { useMemo, useRef, useState } from "react";
import { FileSpreadsheet, Upload } from "lucide-react";
import type { ParsedCsvTable } from "@/lib/csv-parser";
import { Select } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";

export interface CsvColumnField {
  key: string;
  label: string;
  required?: boolean;
}

export function CsvColumnMapper({
  csvText,
  fileName,
  table,
  fields,
  mapping,
  onSourceChange,
  onMappingChange,
  disabled,
  placeholder,
}: {
  csvText: string;
  fileName: string | null;
  table: ParsedCsvTable;
  fields: CsvColumnField[];
  mapping: Record<string, string>;
  onSourceChange: (text: string, uploadedFileName?: string) => void;
  onMappingChange: (fieldKey: string, columnIndex: string) => void;
  disabled?: boolean;
  placeholder?: string;
}) {
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [isDragging, setIsDragging] = useState(false);

  const columnOptions = useMemo(
    () => [
      { value: "", label: "— Not mapped —" },
      ...table.headers.map((h, i) => ({ value: String(i), label: h })),
    ],
    [table.headers]
  );

  const readFile = (file: File) => {
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") {
        onSourceChange(reader.result, file.name);
      }
    };
    reader.readAsText(file);
  };

  const handleFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (file) readFile(file);
  };

  const handleDrop = (e: React.DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setIsDragging(false);
    if (disabled) return;
    const file = e.dataTransfer.files?.[0];
    if (file) readFile(file);
  };

  const hasCsv = table.headers.length > 0;

  return (
    <div className="space-y-4 font-sans">
      <div className="grid grid-cols-1 lg:grid-cols-5 gap-4">
        <div
          onDragOver={(e) => {
            e.preventDefault();
            setIsDragging(true);
          }}
          onDragLeave={() => setIsDragging(false)}
          onDrop={handleDrop}
          onClick={() => !disabled && fileInputRef.current?.click()}
          role="button"
          tabIndex={0}
          onKeyDown={(e) => {
            if ((e.key === "Enter" || e.key === " ") && !disabled) {
              e.preventDefault();
              fileInputRef.current?.click();
            }
          }}
          className={`lg:col-span-2 flex flex-col items-center justify-center rounded-[12px] border border-dashed px-4 py-7 text-center transition-colors cursor-pointer ${
            isDragging
              ? "border-[var(--color-blue)] bg-[var(--color-blue)]/5"
              : "border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 hover:border-[var(--ink-tertiary)]"
          }`}
        >
          <input
            ref={fileInputRef}
            type="file"
            accept=".csv,text/csv"
            onChange={handleFileChange}
            className="hidden"
          />
          <Upload className="h-5 w-5 text-[var(--ink-secondary)] mb-2" />
          <p className="text-xs font-medium text-[var(--ink-primary)]">
            {fileName ? "Replace CSV file" : "Drop a CSV file or click to browse"}
          </p>
          {fileName ? (
            <span className="mt-1.5 inline-flex items-center gap-1.5 text-[11px] text-[var(--color-blue)]">
              <FileSpreadsheet className="h-3.5 w-3.5" />
              <span className="truncate max-w-[200px]">{fileName}</span>
            </span>
          ) : (
            <p className="mt-1 text-[11px] text-[var(--ink-tertiary)]">
              First row should contain column headers
            </p>
          )}
        </div>

        <div className="lg:col-span-3">
          <Textarea
            label="Or paste CSV data"
            rows={5}
            placeholder={placeholder}
            value={csvText}
            onChange={(e) => onSourceChange(e.target.value)}
            disabled={disabled}
            className="font-mono text-xs"
          />
        </div>
      </div>

      {hasCsv && (
        <div className="space-y-3 rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/40 p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs font-semibold text-[var(--ink-primary)]">
              Map CSV Columns
            </span>
            <span className="text-[11px] text-[var(--ink-tertiary)] tabular-nums">
              {table.headers.length} columns · {table.rows.length} rows
            </span>
          </div>

          <div
            className={`grid grid-cols-1 gap-3 ${
              fields.length === 2
                ? "sm:grid-cols-2"
                : fields.length >= 3
                  ? "sm:grid-cols-3"
                  : ""
            }`}
          >
            {fields.map((field) => (
              <Select
                key={field.key}
                label={field.required ? `${field.label} *` : field.label}
                value={mapping[field.key] ?? ""}
                onChange={(e) => onMappingChange(field.key, e.target.value)}
                options={columnOptions}
                disabled={disabled}
                className="h-9 text-xs"
              />
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
