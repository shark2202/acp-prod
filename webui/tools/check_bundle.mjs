#!/usr/bin/env node
import { readFileSync } from "node:fs";
import path from "node:path";
import { gzipSync } from "node:zlib";

const DIST = path.resolve("dist");
const LIMIT = 350 * 1024;
const html = readFileSync(path.join(DIST, "index.html"), "utf8");
const refs = [...html.matchAll(/(?:src|href)="([^"]+\.js)"/g)].map((match) => match[1]);
const files = [...new Set(refs)].map((ref) => path.join(DIST, ref.replace(/^\//, "")));

let total = 0;
for (const file of files) {
  total += gzipSync(readFileSync(file)).length;
}
console.log(`initial js gzip: ${total} bytes across ${files.length} files (limit ${LIMIT})`);
if (total > LIMIT) {
  console.error("bundle budget exceeded");
  process.exit(1);
}
