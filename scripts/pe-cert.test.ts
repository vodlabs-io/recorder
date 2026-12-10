import { expect, test } from "bun:test";
import { mkdtempSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { certTableOffset, clearCertTable } from "./pe-cert";

// pe builds a minimal PE32+ header with 16 data directories, the certificate
// table pointing at address/size, followed by body bytes.
function pe(address: number, size: number, body: number): Uint8Array {
	const lfanew = 0x80;
	const optional = lfanew + 24;
	const dirs = optional + 112;
	const buf = new Uint8Array(dirs + 16 * 8 + body);
	const view = new DataView(buf.buffer);
	view.setUint16(0, 0x5a4d, true);
	view.setUint32(0x3c, lfanew, true);
	view.setUint32(lfanew, 0x00004550, true);
	view.setUint16(optional, 0x20b, true);
	view.setUint32(dirs - 4, 16, true);
	view.setUint32(dirs + 32, address, true);
	view.setUint32(dirs + 36, size, true);
	return buf;
}

function write(bytes: Uint8Array): string {
	const path = join(mkdtempSync(join(tmpdir(), "pe-cert-")), "a.exe");
	writeFileSync(path, bytes);
	return path;
}

function entry(path: string): [number, number] {
	const b = new Uint8Array(readFileSync(path));
	const off = certTableOffset(b);
	const view = new DataView(b.buffer);
	return [view.getUint32(off, true), view.getUint32(off + 4, true)];
}

test("a table pointing past the end is cleared, the file left as it is", () => {
	const path = write(pe(100_215_808, 10_328, 64));
	const size = statSync(path).size;
	expect(clearCertTable(path)).toBe(true);
	expect(entry(path)).toEqual([0, 0]);
	expect(statSync(path).size).toBe(size);
});

test("a table ending the file is cut off with its entry", () => {
	const head = pe(0, 0, 0).length;
	const bytes = pe(head + 32, 64, 32 + 64);
	const path = write(bytes);
	expect(clearCertTable(path)).toBe(true);
	expect(entry(path)).toEqual([0, 0]);
	expect(statSync(path).size).toBe(head + 32);
});

test("a file with no table, or no PE header, is left alone", () => {
	const path = write(pe(0, 0, 16));
	expect(clearCertTable(path)).toBe(false);
	const text = write(new TextEncoder().encode("console.log('not a PE file')"));
	expect(clearCertTable(text)).toBe(false);
	expect(readFileSync(text, "utf8")).toBe("console.log('not a PE file')");
});
