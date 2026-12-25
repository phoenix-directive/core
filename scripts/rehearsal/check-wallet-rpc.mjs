// Read-only. Supply the hash of a successful transaction with nonempty events.
// Use a node with transaction indexing enabled and Node.js 22.4+.
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { resolve } from "node:path";

const [base, chain, expected, hash, ...libraries] = process.argv.slice(2);
assert(libraries.length, "usage: node check-wallet-rpc.mjs RPC CHAIN VERSION HASH RPC_PACKAGE [...]");
assert.match(hash, /^[0-9a-f]{64}$/i);
const endpoint = base.replace(/\/+$/, "");
const call = (method, id) => ({jsonrpc: "2.0", method, id, params: {}});
const status = call("status", 1);
async function http(path, request) {
  const r = await fetch(endpoint + path, {
    signal: AbortSignal.timeout(10000),
    ...(request && {
      method: "POST",
      headers: {"content-type": "application/json"},
      body: JSON.stringify(request),
    }),
  });
  assert(r.ok, String(r.status));
  return r.json();
}

function check(response) {
  assert(!response.error, response.error?.message);
  assert.equal(response.result.node_info.network, chain);
  assert.equal(response.result.node_info.version, expected);
  assert.equal(response.result.sync_info.catching_up, false);
}
check(await http("/status"));
check(await http("/", status));
const batch = await http("/", [call("health", 2), status]);
check(batch.find(x => x.id === 1));
assert(batch.find(x => x.id === 2)?.result);

const ws = new WebSocket(endpoint.replace(/^http/, "ws") + "/websocket");
try {
  const response = await new Promise((accept, reject) => {
    const timer = setTimeout(() => reject(new Error("WebSocket status timed out")), 10000);
    ws.onopen = () => ws.send(JSON.stringify(status));
    ws.onmessage = event => { clearTimeout(timer); accept(event.data); };
    ws.onerror = () => { clearTimeout(timer); reject(new Error("WebSocket error")); };
  });
  check(JSON.parse(response));
  await new Promise((accept, reject) => {
    const timer = setTimeout(() => reject(new Error("NewBlock subscription timed out")), 30000);
    ws.onmessage = event => {
      try {
        const data = JSON.parse(event.data);
        assert(!data.error, data.error?.message);
        if (!data.result?.data) return; // subscription acknowledgement
        assert.equal(data.result.data.value.block.header.chain_id, chain);
        clearTimeout(timer);
        accept();
      } catch (error) {
        clearTimeout(timer);
        reject(error);
      }
    };
    ws.send(JSON.stringify({...call("subscribe", 3), params: {query: "tm.event='NewBlock'"}}));
  });
} finally {
  ws.close();
}

const require = createRequire(import.meta.url);
const raw = (await http("/tx?hash=0x" + hash)).result;
assert.equal(raw.hash.toUpperCase(), hash.toUpperCase());
assert.equal(raw.tx_result.code, 0);
assert(raw.tx_result.events.length);
const attrs = events => events.map(e => [e.type, e.attributes.map(a => [a.key, a.value])]);
for (const path of libraries) {
  const lib = require(resolve(path, "build/index.js"));
  const client = await lib.connectComet(endpoint);
  try {
    if (expected.startsWith("0.38.")) assert(client instanceof lib.Comet38Client);
    const tx = await client.tx({hash: Buffer.from(hash, "hex")});
    const search = await client.txSearch({query: "tx.hash='" + hash.toUpperCase() + "'"});
    assert.equal(search.txs.length, 1);
    for (const item of [tx, search.txs[0]]) {
      assert.equal(Buffer.from(item.hash).toString("hex"), hash.toLowerCase());
      assert.equal(item.result.code, 0);
      assert.deepEqual(attrs(item.result.events), attrs(raw.tx_result.events));
    }
    const block = await client.blockResults(tx.height);
    assert.deepEqual(attrs(block.results[tx.index].events), attrs(raw.tx_result.events));
    console.log(require(resolve(path, "package.json")).version, client.constructor.name, tx.height, "ok");
  } finally {
    client.disconnect();
  }
}
