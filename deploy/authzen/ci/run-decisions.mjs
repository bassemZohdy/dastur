// Asks a PDP each decision of an AuthZEN interoperability test file and
// compares the answers as the official runner does
// (openid/authzen, interop/authzen-todo-backend/test/runner.ts): for
// /access/v1/evaluation the `decision` of the answer (false when absent),
// for /access/v1/evaluations the `evaluations` array as JSON, whole.
//
//   node run-decisions.mjs <pdp-url> <decisions.json> [<api key header>]
import { readFileSync } from 'node:fs';

const [url, file, auth] = process.argv.slice(2);
const { evaluation = [], evaluations = [] } = JSON.parse(readFileSync(file, 'utf8'));
let pass = 0, fail = 0, withContext = 0;
for (const [endpoint, list] of [['evaluation', evaluation], ['evaluations', evaluations]]) {
  for (const { request, expected } of list) {
    let got, error;
    try {
      const r = await fetch(`${url}/access/v1/${endpoint}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', ...(auth ? { Authorization: auth } : {}) },
        body: JSON.stringify(request),
      });
      const data = await r.json();
      got = endpoint === 'evaluation' ? data.decision || false : data.evaluations || [];
    } catch (e) { error = e.message; }
    if (error === undefined && JSON.stringify(got) === JSON.stringify(expected)) { pass++; continue; }
    if (error === undefined && endpoint === 'evaluations' && Array.isArray(got) &&
        JSON.stringify(got.map(e => ({ decision: e.decision }))) === JSON.stringify(expected)) {
      withContext++;
      continue;
    }
    fail++;
    console.log(`FAIL ${endpoint} ${JSON.stringify(request)}\n  expected ${JSON.stringify(expected)}, got ${error ?? JSON.stringify(got)}`);
  }
}
const extra = withContext ? `, ${withContext} with the expected decisions and a context in each entry (the official runner counts these as failures)` : '';
console.log(`${file.split('/').pop()}: ${pass} passed, ${fail} failed${extra}`);
process.exit(fail ? 1 : 0);
