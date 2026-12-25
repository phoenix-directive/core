// Launched by check-core-upgrade against its isolated loopback chain only.
const assert = require("node:assert/strict");
const { createRequire } = require("node:module");
const { randomBytes } = require("node:crypto");
const { resolve } = require("node:path");
const [modules, rpc, recipient, contract, mode] = process.argv.slice(2);
const lib = createRequire(resolve(modules, "../package.json"));
const { Secp256k1Wallet } = lib("@cosmjs/amino");
const { DirectSecp256k1Wallet, Registry } = lib("@cosmjs/proto-signing");
const { SigningStargateClient, defaultRegistryTypes, AminoTypes, createDefaultAminoConverters } = lib("@cosmjs/stargate");
const { MsgExecuteContract } = lib("cosmjs-types/cosmwasm/wasm/v1/tx");
const execute = "/cosmwasm.wasm.v1.MsgExecuteContract";
async function run() {
  assert.match(rpc, /^http:\/\/127\.0\.0\.1:\d+$/);
  const Wallet = mode === "direct" ? DirectSecp256k1Wallet : Secp256k1Wallet;
  const wallet = await Wallet.fromKey(randomBytes(32), "terra");
  const [{address}] = await wallet.getAccounts();
  const registry = new Registry([...defaultRegistryTypes, [execute, MsgExecuteContract]]);
  const options = {registry, broadcastPollIntervalMs: 300, broadcastTimeoutMs: 30000};
  if (mode === "amino") {
    const { createWasmAminoConverters } = lib("@cosmjs/cosmwasm-stargate");
    options.aminoTypes = new AminoTypes({...createDefaultAminoConverters(), ...createWasmAminoConverters()});
  }
  const client = await SigningStargateClient.connectWithSigner(rpc, wallet, options);
  try {
    assert.equal(await client.getChainId(), "pledgeway-m1-scheduled-fixture");
    console.log(address);
    await new Promise(resolve => process.stdin.once("data", resolve));
    process.stdin.pause();
    const account = await client.getSequence(address);
    assert.equal(account.sequence, 0);
    assert(BigInt(account.accountNumber) < 2n**53n);
    const send = {typeUrl:"/cosmos.bank.v1beta1.MsgSend",value:{fromAddress:address,toAddress:recipient,amount:[{denom:"uluna",amount:"1"}]}};
    const call = {typeUrl:execute,value:{sender:address,contract,msg:Buffer.from('{"enqueue":{"value":1}}'),funds:[]}};
    const hashes = [];
    for (const msg of [send, call, send]) {
      const result = await client.signAndBroadcast(address, [msg], {amount:[],gas:"1500000"});
      assert.equal(result.code, 0, result.rawLog);
      hashes.push(result.transactionHash);
      assert.deepEqual(await client.getSequence(address), {...account,sequence:hashes.length});
    }
    console.log(JSON.stringify({mode,account:String(account.accountNumber),hashes}));
  } finally {
    client.disconnect();
  }
}
run().catch(err => { console.error(err.message); process.exitCode = 1; });
