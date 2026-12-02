// The development pseudo-locale (en-XA): English with every letter accented
// and about 35% more length, in brackets. Text that reads plain is not in a
// catalog; a bracket that is cut off marks a label that clips.
import type { Catalog } from "./catalog";

const accented: Record<string, string> = {
	a: "á", b: "ƀ", c: "ç", d: "ð", e: "é", f: "ƒ", g: "ĝ", h: "ĥ", i: "í", j: "ĵ", k: "ķ", l: "ļ", m: "ɱ",
	n: "ñ", o: "ó", p: "þ", q: "ǫ", r: "ŕ", s: "š", t: "ţ", u: "ú", v: "ṽ", w: "ŵ", x: "ẋ", y: "ý", z: "ž",
	A: "Á", B: "Ɓ", C: "Ç", D: "Ð", E: "É", F: "Ƒ", G: "Ĝ", H: "Ĥ", I: "Í", J: "Ĵ", K: "Ķ", L: "Ļ", M: "Ṁ",
	N: "Ñ", O: "Ó", P: "Þ", Q: "Ǫ", R: "Ŕ", S: "Š", T: "Ţ", U: "Ú", V: "Ṽ", W: "Ŵ", X: "Ẋ", Y: "Ý", Z: "Ž",
};

// Placeholders, $t() references and markup tags pass through untouched.
const token = /(\{\{[^}]*\}\}|\$t\([^)]*\)|<\/?\s*[\w-]+\s*\/?>)/;

export function pseudoText(text: string): string {
	let letters = 0;
	const body = text
		.split(token)
		.map((part, i) => {
			if (i % 2 === 1) return part;
			return part.replace(/[A-Za-z]/g, (ch) => {
				letters++;
				return accented[ch] ?? ch;
			});
		})
		.join("");
	const pad = Math.ceil(letters * 0.35);
	return `[${body}${pad > 0 ? ` ${"·".repeat(pad)}` : ""}]`;
}

export function pseudoCatalog(catalog: Catalog): Catalog {
	return Object.fromEntries(
		Object.entries(catalog).map(([k, v]) => [k, typeof v === "string" ? pseudoText(v) : pseudoCatalog(v)]),
	);
}
