// Runs every browser test in sequence; exits non-zero on the first failure.
import { execFileSync } from 'node:child_process';
import { readdirSync } from 'node:fs';
const only = process.argv.slice(2);
const tests = readdirSync(new globalThis.URL('.', import.meta.url))
  .filter(f => f.endsWith('.mjs') && !['lib.mjs', 'run.mjs'].includes(f))
  .filter(f => !only.length || only.some(o => f.includes(o)));
for (const t of tests) {
  console.log(t);
  try {
    execFileSync(process.execPath, [t], { stdio: 'inherit', cwd: new globalThis.URL('.', import.meta.url) });
  } catch {
    console.error(`✗ ${t} failed`);
    process.exit(1);
  }
}
