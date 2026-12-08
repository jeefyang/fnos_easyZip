import type { ArchiveItem, FileNode } from "./types";

export function walkFiles(nodes: FileNode[], out: FileNode[] = []): FileNode[] {
  for (const node of nodes) {
    if (node.kind === "file") out.push(node);
    if (node.children) walkFiles(node.children, out);
  }
  return out;
}

export function allFileIds(archive: ArchiveItem | undefined): string[] {
  if (!archive) return [];
  return walkFiles(archive.files).map((node) => node.id);
}

export function findNode(nodes: FileNode[], id: string | null): FileNode | null {
  if (!id) return null;
  for (const node of nodes) {
    if (node.id === id) return node;
    if (node.children) {
      const found = findNode(node.children, id);
      if (found) return found;
    }
  }
  return null;
}

export function fileSizeLabel(size: number | undefined): string {
  if (!size) return "";
  const units = ["B", "KB", "MB", "GB"];
  let value = size;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return (unit === 0 ? Math.round(value) : value.toFixed(1)) + " " + units[unit];
}
