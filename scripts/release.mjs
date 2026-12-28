#!/usr/bin/env node
// Packages and publishes the GitHub release for the version in VERSION.
//
//   node scripts/release.mjs --dry-run   check the builds and package them; nothing leaves this machine
//   node scripts/release.mjs             the same, then push the tag, create the release and upload the files
//
// GITHUB_TOKEN must hold a token allowed to write the contents of this
// repository (a fine-grained token with "Contents: read and write"). The
// builds come from scripts/build-windows.sh and scripts/build-android.sh.

import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const dryRun = process.argv.includes("--dry-run");

const git = (...args) => run("git", args);
const run = (exe, args) => execFileSync(exe, args, { cwd: root, encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] }).trim();
const say = (what) => console.log(what);
const fail = (what) => {
  console.error(what);
  process.exit(1);
};

const version = readFileSync(join(root, "VERSION"), "utf8").trim();
const tag = `v${version}`;
const exe = join(root, "bin", "ssh-tunnel.exe");
const headlessExe = join(root, "bin", "sshtunnel-headless.exe");
const apk = join(root, "bin", `ssh-tunnel-${version}.apk`);
const zip = `ssh-tunnel-${version}-windows-x64.zip`;
const apkName = `ssh-tunnel-${version}.apk`;
const notesFile = join(root, "bin", "release", `${tag}.md`);

// The source: committed, pushed, and what the builds were made from.
if (git("status", "--porcelain", "--untracked-files=no") !== "") fail("there are uncommitted changes: commit them first");
const head = git("rev-parse", "HEAD");
let pushed = "";
try {
  pushed = git("rev-parse", "@{u}");
} catch {
  // no upstream
}
if (pushed !== head) fail("HEAD is not pushed: push the branch first");

// go version -m tells what a Go binary was built from.
const builtFrom = (file) => {
  const info = run("go", ["version", "-m", file]);
  const pick = (key) => new RegExp(`^\\s*build\\s+${key}=(.*)$`, "m").exec(info)?.[1];
  return { revision: pick("vcs.revision"), modified: pick("vcs.modified") === "true" };
};
const requireBuiltFromHead = (file, what) => {
  const { revision, modified } = builtFrom(file);
  if (revision !== head || modified) {
    fail(
      `${what} was not built from the pushed commit ` +
        `(${revision ? revision.slice(0, 7) : "without VCS information"}${modified ? ", with uncommitted changes" : ""}): rebuild it`,
    );
  }
};

const powershell = (script) => run("powershell.exe", ["-NoProfile", "-Command", script]);
// Lists the files inside a zip (an APK is one).
const zipEntries = (file) => powershell(`Add-Type -AssemblyName System.IO.Compression.FileSystem
$z = [IO.Compression.ZipFile]::OpenRead('${file}')
$z.Entries | ForEach-Object { $_.FullName }
$z.Dispose()`).split(/\r?\n/);

say(`${tag} from ${head.slice(0, 7)}`);
for (const file of [exe, headlessExe, apk]) {
  if (!existsSync(file)) fail(`${basename(file)} is missing: run the build scripts first`);
}
requireBuiltFromHead(exe, "ssh-tunnel.exe");
requireBuiltFromHead(headlessExe, "sshtunnel-headless.exe");
const fileVersion = powershell(`(Get-Item '${exe}').VersionInfo.FileVersion`);
if (fileVersion !== `${version}.0`) fail(`ssh-tunnel.exe carries version ${fileVersion}, VERSION says ${version}`);
say(`  ssh-tunnel.exe, sshtunnel-headless.exe: built from the pushed commit, version ${fileVersion}`);

// The engine library gomobile puts in an APK carries no VCS information, so
// the package is checked by what it declares and carries: its version, and
// the web UI, which must be the one on disk.
const properties = join(root, "android", "local.properties");
const sdk = existsSync(properties)
  ? /^sdk\.dir=(.*)$/m.exec(readFileSync(properties, "utf8"))?.[1].trim().replace(/\\(.)/g, "$1")
  : process.env.ANDROID_HOME;
if (!sdk) fail("cannot find the Android SDK: android/local.properties or ANDROID_HOME");
const buildTools = readdirSync(join(sdk, "build-tools")).sort((a, b) => a.localeCompare(b, undefined, { numeric: true })).at(-1);
const badging = run(join(sdk, "build-tools", buildTools, "aapt2.exe"), ["dump", "badging", apk]);
const versionName = /versionName='([^']*)'/.exec(badging)?.[1];
if (versionName !== version) fail(`the APK declares version ${versionName}, VERSION says ${version}`);
const inApk = zipEntries(apk).filter((e) => /^assets\/assets\/index-.*\.js$/.test(e)).map((e) => basename(e)).sort();
const onDisk = readdirSync(join(root, "ui", "dist", "assets")).filter((f) => /^index-.*\.js$/.test(f)).sort();
if (inApk.length !== 1 || inApk[0] !== onDisk[0]) fail("the APK does not carry the web UI in ui/dist: rebuild it");
say(`  ${apkName}: declares ${versionName} and carries ${onDisk[0]}`);

// The tag marks the commit the packages are made from.
if (git("tag", "-l", tag)) {
  if (git("rev-parse", `${tag}^{commit}`) !== head) fail(`${tag} already exists and points at another commit`);
} else {
  git("tag", "-a", tag, "-m", tag, head);
}
say(`  tag ${tag} -> ${head.slice(0, 7)}`);

// The packages.
const out = join(root, "bin", "release", tag);
rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });
copyFileSync(apk, join(out, apkName));
powershell(`Compress-Archive -LiteralPath '${exe}','${headlessExe}' -DestinationPath '${join(out, zip)}' -Force`);
const sha256 = (file) => createHash("sha256").update(readFileSync(file)).digest("hex");
const files = [zip, apkName];
writeFileSync(
  join(out, "SHA256SUMS.txt"),
  files.map((f) => `${sha256(join(out, f))}  ${f}`).join("\n") + "\n",
);
for (const f of [...files, "SHA256SUMS.txt"]) say(`  ${join(out, f)}  (${readFileSync(join(out, f)).length} bytes)`);

// The notes are written next to the packages; without them, the commits since
// the previous tag stand in.
let notes;
if (existsSync(notesFile)) {
  notes = readFileSync(notesFile, "utf8");
} else {
  const previous = git("tag", "--list", "--sort=-creatordate", "--merged", head).split(/\r?\n/).filter((t) => t && t !== tag)[0];
  notes = previous ? git("log", "--oneline", `${previous}..${head}`) : git("log", "--oneline", head);
}
say(notesFile);
say(notes);

if (dryRun) {
  say("dry run: nothing was pushed or published");
  process.exit(0);
}

// Publishing.
const token = process.env.GITHUB_TOKEN;
if (!token) fail("GITHUB_TOKEN is not set: it needs a token allowed to write the contents of this repository");
const slug = /^((?:git@github\.com:|https?:\/\/github\.com\/))(.+?)(?:\.git)?\/?$/.exec(git("remote", "get-url", "origin"))?.[2];
if (!slug) fail("cannot tell the GitHub repository from the origin remote");
const headers = {
  Authorization: `Bearer ${token}`,
  Accept: "application/vnd.github+json",
  "X-GitHub-Api-Version": "2022-11-28",
};
const api = async (path, init = {}) => {
  const res = await fetch(`https://api.github.com/repos/${slug}${path}`, { ...init, headers: { ...headers, ...init.headers } });
  if (init.notFound === res.status) return null;
  if (!res.ok) fail(`${init.method ?? "GET"} ${path}: ${res.status} ${await res.text()}`);
  return res.status === 204 ? null : res.json();
};

if (!git("ls-remote", "--tags", "origin", `refs/tags/${tag}`)) git("push", "origin", `refs/tags/${tag}`);
say(`  tag ${tag} is on ${slug}`);

let release = await api(`/releases/tags/${tag}`, { notFound: 404 });
if (release) {
  release = await api(`/releases/${release.id}`, { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ body: notes }) });
  say("  the release existed; its notes were replaced");
} else {
  // A draft until every file is attached: nobody is to see a half-filled release.
  release = await api("/releases", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ tag_name: tag, name: tag, body: notes, draft: true, prerelease: false }),
  });
  say("  draft release created");
}

for (const name of [...files, "SHA256SUMS.txt"]) {
  if (release.assets.some((a) => a.name === name)) {
    say(`  ${name} was already attached and is left alone`);
    continue;
  }
  const res = await fetch(`https://uploads.github.com/repos/${slug}/releases/${release.id}/assets?name=${encodeURIComponent(name)}`, {
    method: "POST",
    headers: { ...headers, "Content-Type": "application/octet-stream" },
    body: readFileSync(join(out, name)),
  });
  if (!res.ok) fail(`uploading ${name}: ${res.status} ${await res.text()}`);
  say(`  uploaded ${name}`);
}

if (release.draft) {
  await api(`/releases/${release.id}`, { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ draft: false }) });
  say("  published");
}

const final = await api(`/releases/${release.id}`);
for (const a of final.assets) say(`  ${a.name}  ${a.size} bytes  ${a.state}`);
say(final.html_url);
