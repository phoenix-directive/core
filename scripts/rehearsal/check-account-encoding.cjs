// Offline serialization only. No credentials or RPC connections.
const assert = require("node:assert/strict");
const { createRequire } = require("node:module");
const { resolve } = require("node:path");
const paths = process.argv.slice(2);
assert(paths.length, "supply installed node_modules directories");
for (const dir of paths) {
  const lib = createRequire(resolve(dir, "../package.json"));
  const direct = lib("@cosmjs/proto-signing");
  const amino = lib("@cosmjs/amino");
  const {SignDoc} = lib("cosmjs-types/cosmos/tx/v1beta1/tx");
  const version = require(resolve(dir,"@cosmjs/stargate/package.json")).version;
  const old = version === "0.38.1";
  assert(old || version === "0.39.0", version);
  for (const n of [0n, 2n**53n-1n, 2n**53n+1n, 2n**64n-1n]) {
    const unsafe = n > BigInt(Number.MAX_SAFE_INTEGER);
    const value = old ? Number(n) : n;
    const chain = "offline-fixture";
    const proto = () => {
      const doc = direct.makeSignDoc(new Uint8Array(), new Uint8Array(), chain, value);
      return SignDoc.decode(direct.makeSignBytes(doc)).accountNumber;
    };
    const json = () => {
      const doc = amino.makeSignDoc([], {amount: [], gas: "0"}, chain, "", value, 0);
      return BigInt(JSON.parse(Buffer.from(amino.serializeSignDoc(doc)).toString()).account_number);
    };
    if (unsafe && old) {
      assert.notEqual(BigInt(value), n);
      assert.throws(json);
      console.log(version, String(n), "unsupported number input");
    } else {
      assert.equal(proto(), n);
      assert.equal(json(), n);
      console.log(version, String(n), "Direct and Amino round trip");
    }
  }
}
