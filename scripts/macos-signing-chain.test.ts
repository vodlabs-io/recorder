import { afterAll, beforeAll, describe, expect, test } from "bun:test";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

// macos-signing-chain.sh decides what goes into the .p12 the darwin binaries
// are signed with, and a chain that stops short of the root is what broke
// their designated requirement (issue #140). These tests run it against a
// throwaway chain shaped like Apple's: a root, a Developer ID intermediate
// carrying Apple's marker extension, and an identity with Apple's critical
// extension.

const SCRIPT = join(import.meta.dir, "macos-signing-chain.sh");
const PASSWORD = "test-password";

const EXTENSIONS = `
[root]
basicConstraints = critical, CA:TRUE
keyUsage = critical, keyCertSign, cRLSign
subjectKeyIdentifier = hash
[intermediate]
basicConstraints = critical, CA:TRUE, pathlen:0
keyUsage = critical, keyCertSign, cRLSign
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid
1.2.840.113635.100.6.2.6 = DER:05:00
[identity]
basicConstraints = critical, CA:FALSE
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid
1.2.840.113635.100.6.1.13 = critical, DER:05:00
`;

const hasOpenSSL = Bun.which("openssl") !== null;
// The script runs under bash in the Linux release job. Windows has no bash of
// its own: Git Bash or WSL stand in with their own path rules, and OpenSSL
// writes CRLF there. So the tests run on Linux and macOS only.
const isWindows = process.platform === "win32";
let dir = "";

function openssl(...args: string[]): string {
	const res = Bun.spawnSync(["openssl", ...args], {
		cwd: dir,
		env: { ...process.env, P12_PASSWORD: PASSWORD },
		stdout: "pipe",
		stderr: "pipe",
	});
	if (res.exitCode !== 0) {
		throw new Error(`openssl ${args[0]} failed: ${res.stderr.toString()}`);
	}
	return res.stdout.toString();
}

// issue makes a key and a certificate for subject, self-signed or signed by
// the CA named issuer.
function issue(name: string, subject: string, section: string, issuer?: string): void {
	openssl("req", "-new", "-newkey", "rsa:2048", "-nodes", "-keyout", `${name}.key`,
		"-out", `${name}.csr`, "-subj", subject);
	const signer = issuer
		? ["-CA", `${issuer}.pem`, "-CAkey", `${issuer}.key`, "-CAcreateserial"]
		: ["-signkey", `${name}.key`];
	openssl("x509", "-req", "-in", `${name}.csr`, ...signer, "-days", "30",
		"-extfile", "ext.cnf", "-extensions", section, "-out", `${name}.pem`);
}

// p12 bundles the identity with the given CA certificates, base64-encoded as
// the MACOS_SIGN_P12 secret is.
function p12(...cas: string[]): string {
	const args = ["pkcs12", "-export", "-inkey", "identity.key", "-in", "identity.pem",
		"-passout", "env:P12_PASSWORD", "-out", "in.p12"];
	if (cas.length > 0) {
		writeFileSync(join(dir, "cas.pem"), cas.map((c) => readFileSync(join(dir, `${c}.pem`))).join(""));
		args.push("-certfile", "cas.pem");
	}
	openssl(...args);
	return readFileSync(join(dir, "in.p12")).toString("base64");
}

function runScript(p12Base64: string, root = "root") {
	const out = join(dir, "out.p12");
	rmSync(out, { force: true });
	const res = Bun.spawnSync(["bash", SCRIPT, out], {
		env: {
			...process.env,
			MACOS_SIGN_P12: p12Base64,
			MACOS_SIGN_PASSWORD: PASSWORD,
			MACOS_SIGN_ROOT_CA: join(dir, `${root}.pem`),
		},
		stdout: "pipe",
		stderr: "pipe",
	});
	return { exitCode: res.exitCode, stderr: res.stderr.toString(), out };
}

// subjects lists the common names of the certificates in a .p12, in order.
function subjects(p12Path: string): string[] {
	return openssl("pkcs12", "-in", p12Path, "-passin", "env:P12_PASSWORD", "-nokeys")
		.split("\n")
		.filter((line) => line.startsWith("subject="))
		.map((line) => line.replace(/.*CN ?= ?/, ""));
}

describe.skipIf(!hasOpenSSL || isWindows)("macos-signing-chain.sh", () => {
	beforeAll(() => {
		dir = mkdtempSync(join(tmpdir(), "signing-chain-"));
		writeFileSync(join(dir, "ext.cnf"), EXTENSIONS);
		issue("root", "/O=Apple Inc./CN=Test Root CA", "root");
		issue("intermediate", "/O=Apple Inc./OU=G2/CN=Test Developer ID CA", "intermediate", "root");
		issue("identity", "/O=Test LLC/OU=TEAM123456/CN=Developer ID Application: Test LLC", "identity", "intermediate");
		issue("stranger", "/O=Elsewhere/CN=Some Other Root", "root");
	});

	afterAll(() => {
		if (dir) rmSync(dir, { recursive: true, force: true });
	});

	test("adds the root to an identity that carries only its intermediate", () => {
		const res = runScript(p12("intermediate"));
		expect(res.stderr).toContain("wrote");
		expect(res.exitCode).toBe(0);
		expect(subjects(res.out)).toEqual([
			"Developer ID Application: Test LLC",
			"Test Developer ID CA",
			"Test Root CA",
		]);
	});

	test("leaves a .p12 that already holds the root with one copy of it", () => {
		const res = runScript(p12("intermediate", "root"));
		expect(res.exitCode).toBe(0);
		expect(subjects(res.out)).toEqual([
			"Developer ID Application: Test LLC",
			"Test Developer ID CA",
			"Test Root CA",
		]);
	});

	test("keeps the identity's own key under the same password", () => {
		const res = runScript(p12("intermediate"));
		expect(res.exitCode).toBe(0);
		const keyOut = openssl("pkcs12", "-in", res.out, "-passin", "env:P12_PASSWORD",
			"-nocerts", "-nodes", "-out", "out-key.pem");
		expect(keyOut).toBe("");
		expect(openssl("pkey", "-in", "out-key.pem", "-pubout"))
			.toBe(openssl("x509", "-in", "identity.pem", "-noout", "-pubkey"));
	});

	test("refuses an identity whose intermediate is missing", () => {
		const res = runScript(p12());
		expect(res.exitCode).not.toBe(0);
		expect(res.stderr).toContain("doesn't chain to root.pem");
	});

	test("refuses an identity that isn't issued under the root", () => {
		const res = runScript(p12("intermediate"), "stranger");
		expect(res.exitCode).not.toBe(0);
		expect(res.stderr).toContain("doesn't chain to stranger.pem");
	});
});
