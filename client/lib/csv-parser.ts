export const EMAIL_REGEX = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

export interface ParsedCsvTable {
  headers: string[];
  rows: string[][];
}

/** Splits a single CSV line, respecting double-quoted cells and escaped quotes (""). */
export function parseCsvLine(line: string): string[] {
  const cells: string[] = [];
  let current = "";
  let inQuotes = false;

  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (inQuotes) {
      if (ch === '"') {
        if (line[i + 1] === '"') {
          current += '"';
          i++;
        } else {
          inQuotes = false;
        }
      } else {
        current += ch;
      }
    } else if (ch === '"') {
      inQuotes = true;
    } else if (ch === ",") {
      cells.push(current.trim());
      current = "";
    } else {
      current += ch;
    }
  }
  cells.push(current.trim());
  return cells;
}

/** Parses raw CSV text into headers + data rows, stripping UTF-8 BOM if present. */
export function parseCsvTable(raw: string): ParsedCsvTable {
  const lines = raw
    .replace(/^\uFEFF/, "")
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean);

  if (lines.length === 0) {
    return { headers: [], rows: [] };
  }

  const headers = parseCsvLine(lines[0]).map((h, i) => h || `Column ${i + 1}`);
  const rows = lines.slice(1).map((line) => parseCsvLine(line));
  return { headers, rows };
}

/** Returns the string column index matching any alias (exact match preferred over substring). */
export function autoMatchColumn(headers: string[], aliases: string[]): string {
  const lower = headers.map((h) => h.trim().toLowerCase());
  for (const alias of aliases) {
    const exact = lower.findIndex((h) => h === alias);
    if (exact !== -1) return String(exact);
  }
  for (const alias of aliases) {
    const partial = lower.findIndex((h) => h.includes(alias));
    if (partial !== -1) return String(partial);
  }
  return "";
}
