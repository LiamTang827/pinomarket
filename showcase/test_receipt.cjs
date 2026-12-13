// Exercise the browser path with the actual Go files and Node's Web Crypto.
const test = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const {webcrypto} = require("node:crypto");
const vm = require("node:vm");

const read = path => readFileSync(join(__dirname, path), "utf8");
const source = new vm.Script(read("web/receipt.js"));
const url = new URL("https://example.org/pinomarket/explorer.html");
function fixture(slug = "brazil", crypto = webcrypto) {
  const folder = "../examples/markets/" + slug + "/";
  const files = {proof:read(folder + "alice-proof.json"), manifest:read(folder + "manifest.json")};
  const {context, peers, policy} = JSON.parse(files.manifest);
  const {receipt, snapshot} = JSON.parse(files.proof);
  const packet = receipt.packet.time_proof.claim.packet_id;
  const batch = {
    context, market:slug, price:policy.price_cents, ordering:policy.ordering, nodes:policy.nodes,
    quorum:policy.quorum, threshold:policy.threshold, round:receipt.packet.header.round,
    packet, orders:[{owner:"alice",packet}], lockId:snapshot.services[0].id,
    lockHeight:snapshot.services[0].height, manifest:"./manifest.json", proof:"./alice-proof.json",
    peers:peers.map(p=>({id:p.id, key:p.public_key, promised:receipt.promises.some(s=>s.node===p.id)})),
  };
  const window = {crypto, location:url};
  const fetch = async (path, options) => {
    assert.equal(options.mode, "same-origin");
    assert.equal(options.redirect, "error");
    const key = {"/pinomarket/manifest.json":"manifest", "/pinomarket/alice-proof.json":"proof"}[path.pathname];
    return {ok:!!key, text:async()=>files[key]};
  };
  source.runInNewContext({window, URL, atob, btoa, TextEncoder, fetch});
  return {batch, files, check:()=>window.checkPromises(batch)};
}
test("all recorded markets have distinct valid admission signatures", async () => {
  for (const {id} of JSON.parse(read("web/markets.json"))) {
    const {batch, check} = fixture(id);
    const {count,nodes} = await check();
    const expected = batch.peers.filter(p=>p.promised).map(p=>p.id);
    assert.equal(count, expected.length);
    assert.deepEqual([...nodes], expected);
  }
});
test("reject altered signatures and single-nanosecond timestamp changes", async () => {
  const {files, check} = fixture();
  const original = files.proof;
  const {packet,promises} = JSON.parse(original).receipt;
  for (const value of [packet.signature, promises[0].signature]) {
    files.proof = original.replace(value, (value[0] === "A" ? "B":"A") + value.slice(1));
    await assert.rejects(check(), /签名无效/);
  }
  const ns = original.match(/"promises":\[.*?"received_unix_nano":(\d+)/)[1];
  files.proof = original.replaceAll(ns, String(BigInt(ns) + 1n));
  await assert.rejects(check(), /受理签名无效/);
});
test("enforce distinct IDs and quorum even if the page claims otherwise", async () => {
  const {files, check} = fixture();
  const original = files.proof;
  const prefix = original.indexOf('"promises":[') + '"promises":['.length;
  const end = original.indexOf("]", prefix);
  const first = original.slice(prefix, original.indexOf("},{", prefix)+1);
  files.proof = original.slice(0,prefix) + first + original.slice(end);
  await assert.rejects(check(), /未达到门槛/);
  files.proof = original.slice(0,prefix) + first + "," + original.slice(prefix);
  await assert.rejects(check(), /重复/);
});
test("reject cross-market proofs, altered manifests, mismatched listings and wrong signer summaries", async () => {
  const {files, check} = fixture();
  files.proof = fixture("bitcoin").files.proof;
  await assert.rejects(check(), /网络/);
  const altered = fixture();
  altered.files.manifest = altered.files.manifest.replace('"price_cents":24', '"price_cents":25');
  await assert.rejects(altered.check(), /网络/);
  for (const change of [{market:"bitcoin"}, {round:0}, {packet:"0".repeat(64)}, {lockId:""},
                         {quorum:1}, {price:25}, {ordering:"identity"}]) {
    const sample = fixture();
    Object.assign(sample.batch, change);
    await assert.rejects(sample.check());
  }
  const sample = fixture();
  sample.batch.peers[0].promised = false;
  await assert.rejects(sample.check(), /页面展示/);
  sample.batch.peers[0].key = sample.batch.peers[1].key;
  await assert.rejects(sample.check(), /签名公钥/);
});
test("reject other origins and report unsupported Ed25519", async () => {
  const {batch, check} = fixture();
  batch.proof = "https://elsewhere.example/proof";
  await assert.rejects(check(), /本站/);
  const noEd25519 = {
    subtle:{digest:webcrypto.subtle.digest.bind(webcrypto.subtle),
      importKey:async()=>{throw new DOMException("unavailable","NotSupportedError");}},
  };
  await assert.rejects(fixture("bitcoin", noEd25519).check(), /命令行/);
});
