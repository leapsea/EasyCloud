// Turns a drop into files and folders. DataTransfer.files lists a dropped
// folder as one bogus "file" (size 0 or 4096, unreadable), so folders are
// walked through the entries API instead: every file keeps the folder path it
// had relative to the drop, and empty folders are kept too.

export interface DroppedFile { file: File; dir: string } // dir: relative, "" for the drop root
export interface Dropped { files: DroppedFile[]; dirs: string[] } // dirs: relative, parents first

// Must be called synchronously inside the drop handler: the DataTransfer is
// emptied once the event returns, so the entries are taken before any await.
export function takeEntries(dt: DataTransfer | null): FileSystemEntry[] | null {
  if (!dt?.items?.length || typeof DataTransferItem.prototype.webkitGetAsEntry !== 'function') return null
  const out: FileSystemEntry[] = []
  for (const item of dt.items) {
    if (item.kind !== 'file') continue
    const e = item.webkitGetAsEntry()
    if (e) out.push(e)
  }
  return out
}

const fileOf = (e: FileSystemFileEntry) => new Promise<File>((resolve, reject) => e.file(resolve, reject))

// readEntries returns a batch (Chrome: at most 100) per call; repeat until empty.
async function children(d: FileSystemDirectoryEntry): Promise<FileSystemEntry[]> {
  const reader = d.createReader()
  const all: FileSystemEntry[] = []
  for (;;) {
    const batch = await new Promise<FileSystemEntry[]>((resolve, reject) => reader.readEntries(resolve, reject))
    if (!batch.length) return all
    all.push(...batch)
  }
}

export async function walk(entries: FileSystemEntry[]): Promise<Dropped> {
  const res: Dropped = { files: [], dirs: [] }
  async function visit(e: FileSystemEntry, parent: string) {
    if (e.isFile) {
      res.files.push({ file: await fileOf(e as FileSystemFileEntry), dir: parent })
    } else if (e.isDirectory) {
      const rel = parent ? `${parent}/${e.name}` : e.name
      res.dirs.push(rel)
      for (const c of await children(e as FileSystemDirectoryEntry)) await visit(c, rel)
    }
  }
  for (const e of entries) await visit(e, '')
  return res
}
