// Clears a PE file's certificate table entry when it no longer describes a
// signature the file holds.
//
// A resource edit after signing, such as Electrobun embedding the app icon in
// bun.exe, leaves the original signature's table entry pointing at data that
// moved or is gone. Signers refuse such a file ("Invalid data directory"), so
// the entry is cleared first; a table still sitting at the end of the file is
// cut off with it.

import { closeSync, ftruncateSync, openSync, readSync, writeSync, fstatSync } from "node:fs";

const CERT_TABLE = 4; // index of the certificate table among the data directories

// certTableOffset returns the file offset of the certificate table's data
// directory entry, or -1 when the header is not a PE image's.
export function certTableOffset(head: Uint8Array): number {
	const view = new DataView(head.buffer, head.byteOffset, head.byteLength);
	if (head.length < 0x40 || view.getUint16(0, true) !== 0x5a4d) return -1; // "MZ"
	const pe = view.getUint32(0x3c, true);
	if (pe + 24 + 2 > head.length || view.getUint32(pe, true) !== 0x00004550) return -1; // "PE\0\0"
	const optional = pe + 24;
	const magic = view.getUint16(optional, true);
	const dirs = magic === 0x20b ? optional + 112 : magic === 0x10b ? optional + 96 : -1;
	if (dirs < 0) return -1;
	const count = view.getUint32(dirs - 4, true);
	const entry = dirs + CERT_TABLE * 8;
	if (count <= CERT_TABLE || entry + 8 > head.length) return -1;
	return entry;
}

// clearCertTable empties the certificate table entry of a PE file whose
// signature is not valid, cutting the table off when it ends the file. It
// returns whether the file had an entry to clear.
export function clearCertTable(path: string): boolean {
	const fd = openSync(path, "r+");
	try {
		const head = new Uint8Array(4096);
		const n = readSync(fd, head, 0, head.length, 0);
		const entry = certTableOffset(head.subarray(0, n));
		if (entry < 0) return false;
		const view = new DataView(head.buffer);
		const address = view.getUint32(entry, true);
		const size = view.getUint32(entry + 4, true);
		if (address === 0 && size === 0) return false;
		writeSync(fd, new Uint8Array(8), 0, 8, entry);
		if (address > 0 && address + size === fstatSync(fd).size) ftruncateSync(fd, address);
		return true;
	} finally {
		closeSync(fd);
	}
}
