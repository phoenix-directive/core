// Usage: node check-block-events.cjs block_results.json /path/to/node_modules/@cosmjs/tendermint-rpc [...]
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const baseline = process.argv[2] === "--phoenix";
const [file, ...libraries] = process.argv.slice(baseline ? 3 : 2);
assert(libraries.length);
const response = JSON.parse(fs.readFileSync(file));
const raw = response.result;
assert(raw.finalize_block_events?.length, "select a block with finalization events");
for (const lib of libraries) {
  const decode = name => require(path.resolve(lib, "build", name, "adaptor/responses.js"))
    .Responses.decodeBlockResults(response);
  const legacy = decode("tendermint37");
  const modern = decode("comet38");
  const all = [...legacy.beginBlockEvents, ...legacy.endBlockEvents];
  assert.equal(modern.finalizeBlockEvents.length, raw.finalize_block_events.length);
  if (!baseline) assert.deepEqual(all, modern.finalizeBlockEvents);
  assert.deepEqual(legacy.results.map(tx => tx.events), modern.results.map(tx => tx.events));
  console.log(require(path.resolve(lib, "package.json")).version, raw.height,
              modern.finalizeBlockEvents.length, "modern events,", all.length, "legacy events,", legacy.results.length, "transactions");
}
