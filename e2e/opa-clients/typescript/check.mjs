// Driver of the TypeScript client of OPA (@open-policy-agent/opa, pinned in
// package.json and package-lock.json). It runs the cases that the Go test
// e2e/opa_clients_test.go sends on stdin, through the public API of the
// client, and writes one JSON line per case: the outcome the client gave.
// It decides nothing: the Go test compares the outcomes with the table.
import { OPAClient } from "@open-policy-agent/opa";

const input = JSON.parse(await readStdin());

// Each auth mode is a client: the library sends the bearer token it was given.
const clients = {
  good: new OPAClient(input.url, { sdk: { bearerAuth: input.key } }),
  bad: new OPAClient(input.url, { sdk: { bearerAuth: input.badKey } }),
  none: new OPAClient(input.url),
};

for (const c of input.cases) {
  const outcome = await runCase(c);
  process.stdout.write(JSON.stringify({ name: c.name, ...outcome }) + "\n");
}

// runCase makes one call and reports what the library gave: a value, no value
// (undefined) or the error it raised.
async function runCase(c) {
  try {
    const value = await call(clients[c.auth], c);
    if (value === undefined) return { outcome: "undefined" };
    if (c.op === "evaluateBatch") return batchOutcome(value);
    return { outcome: "value", value };
  } catch (e) {
    return { outcome: "error", error: describe(e) };
  }
}

// call maps a case to the library's own method for it.
async function call(client, c) {
  switch (c.op) {
    case "check":
      return client.evaluate(c.path, c.input, { fromResult: (r) => r === true });
    case "evaluate":
      return client.evaluate(c.path, c.input);
    case "evaluateDefault":
      return client.evaluateDefault(c.input);
    case "evaluateBatch":
      return client.evaluateBatch(c.path, c.input);
    case "get": {
      // The low-level client sends GET /v1/data/{path} with no input.
      const { OpaApiClient } = await import("@open-policy-agent/opa/sdk/sdk.js");
      const sdk = new OpaApiClient({ serverURL: input.url, bearerAuth: input.key });
      const res = await sdk.executePolicy({ path: c.path });
      return res.successfulPolicyResponse?.result;
    }
    default:
      throw new Error("unknown op " + c.op);
  }
}

// batchOutcome reports a batch as an error when any of its entries failed.
function batchOutcome(map) {
  const entries = Object.entries(map);
  const failed = entries.find(([, v]) => v instanceof Error);
  if (failed) return { outcome: "error", error: describe(failed[1]), value: map };
  return { outcome: "value", value: Object.fromEntries(entries.map(([k, v]) => [k, v])) };
}

function describe(e) {
  const status = e?.statusCode ?? e?.status;
  return `${e?.constructor?.name ?? "Error"}${status ? " " + status : ""}: ${e?.message ?? String(e)}`;
}

async function readStdin() {
  let text = "";
  for await (const chunk of process.stdin) text += chunk;
  return text;
}
