// Browser check for Alice's admission promises. The independent Go verifier
// also checks the committed state, queue, threshold decryption and execution.
(() => {
  "use strict";
  const encoder = new TextEncoder();
  const unsupported = "当前浏览器不支持 Ed25519 验签，请用命令行验证器复核。";
  class InvalidReceipt extends Error {}
  function requireThat(ok, reason) {
    if (!ok) throw new InvalidReceipt(reason);
  }

  // These two int64 fields exceed JS safe integer precision. Preserve decimal
  // digits and the original Go field order. Require a lossless round trip for
  // the compact JSON emitted by this pilot before using any signed bytes.
  function encode(value) {
    return JSON.stringify(value).replace(/"((?:received_)?unix_nano)":"(\d+)"/g, '"$1":$2');
  }
  async function read(path) {
    const url = new URL(path, window.location.href);
    requireThat(url.origin === window.location.origin && /^https?:$/.test(url.protocol),
      "只能核对本站的网络清单和订单证明。");
    const response = await fetch(url, {mode:"same-origin", redirect:"error", cache:"no-store"});
    requireThat(response.ok, "无法下载网络清单或订单证明。");
    const raw = (await response.text()).trim();
    const result = JSON.parse(raw.replace(/"((?:received_)?unix_nano)":(\d+)/g, '"$1":"$2"'));
    requireThat(encode(result) === raw, "请使用本批次的原始 Go 文件，避免签名字段或时间精度变化。");
    return result;
  }
  async function digest(value) {
    const bytes = await window.crypto.subtle.digest("SHA-256", encoder.encode(encode(value)));
    return Array.from(new Uint8Array(bytes), b => b.toString(16).padStart(2,"0")).join("");
  }
  function decode(base64, length) {
    const data = atob(base64);
    requireThat(data.length === length && btoa(data) === base64, "公钥或签名的格式不正确。");
    return Uint8Array.from(data, ch => ch.charCodeAt(0));
  }
  async function verify(key, signature, body, reason) {
    const subtle = window.crypto.subtle;
    const publicKey = await subtle.importKey("raw", decode(key,32), "Ed25519", false, ["verify"]);
    const ok = await subtle.verify("Ed25519", publicKey, decode(signature,64), encoder.encode(encode(body)));
    requireThat(ok, reason);
  }

  async function check(batch) {
    requireThat(window.crypto?.subtle, unsupported);
    const [manifest, proof] = await Promise.all([read(batch.manifest), read(batch.proof)]);
    const {policy, peers, context} = manifest;
    const {packet, promises} = proof.receipt;
    const {header, time_proof: timing} = packet;
    requireThat(manifest.version === "pinocchio/live/v0.3" && proof.version === "pinomarket/order-result/v1" &&
      context === batch.context && context === proof.snapshot.context &&
      await digest({...manifest, context:""}) === context, "网络清单或证明与所选网络不一致。");
    requireThat(policy.listing === batch.market && policy.price_cents === batch.price &&
      policy.ordering === "aion" && batch.ordering === policy.ordering && policy.ingress === "software" &&
      policy.nodes === batch.nodes && policy.nodes >= 4 && policy.nodes <= 10 &&
      policy.quorum === policy.nodes - Math.floor((policy.nodes - 1)/3) && policy.quorum === batch.quorum &&
      policy.threshold === batch.threshold && peers.length === batch.nodes && batch.peers.length === batch.nodes,
      "市场、排序规则或节点门槛与网络清单不一致。");
    const keys = new Map();
    for (const [index, peer] of peers.entries()) {
      const listed = batch.peers[index];
      requireThat(peer.index === index && peer.id === listed.id && peer.public_key === listed.key &&
        !keys.has(peer.id), "节点或签名公钥与批次记录不符。");
      keys.set(peer.id, peer);
    }
    requireThat(new Set(peers.flatMap(p=>[p.public_key, p.ingress_public_key])).size === peers.length * 2,
      "网络清单中有重复的签名公钥。");

    // Packet.core() omits time_proof and keeps a null outer signature.
    const core = {...packet, signature:null, time_proof:undefined};
    const id = await digest(core);
    const alice = batch.orders.find(item => item.owner === "alice");
    const lock = proof.snapshot.services.find(s => s.id === batch.lockId);
    requireThat(header.domain === manifest.version && header.owner === "alice" && header.nonce === 0 &&
      header.round === batch.round && header.context === context && id === batch.packet &&
      id === alice?.packet && lock?.items.includes(id) && lock.height === batch.lockHeight &&
      timing.claim.context === context && timing.claim.round === batch.round && timing.claim.packet_id === id,
      "Alice 的密文、轮次或批次标识不匹配。");
    await verify(manifest.users.alice, packet.signature, core, "Alice 的密文签名无效。");

    const timeID = await digest(timing);
    const seen = new Set();
    for (const promise of promises) {
      const peer = keys.get(promise.node);
      const ingress = promise.ingress;
      requireThat(peer && !seen.has(peer.id), "受理承诺中含有未知或重复的节点。");
      requireThat(promise.context === context && promise.round === batch.round && promise.id === id &&
        promise.time_proof_id === timeID && ingress.mode === policy.ingress &&
        ingress.context === context && ingress.node === peer.id && ingress.round === batch.round &&
        ingress.id === id, "受理承诺、入口记录与订单不一致。");
      await verify(peer.public_key, promise.signature, {...promise, signature:null}, "节点受理签名无效。");
      await verify(peer.ingress_public_key, ingress.signature,
        {domain:"pinocchio/ingress-record/v0.1", record:{...ingress, signature:null}}, "入口记录签名无效。");
      seen.add(peer.id);
    }
    requireThat(seen.size >= policy.quorum, "有效受理承诺未达到门槛。");
    requireThat(batch.peers.every(p=>p.promised === seen.has(p.id)), "签名节点与页面展示的受理记录不一致。");
    return {count:seen.size, nodes:batch.peers.filter(p=>p.promised).map(p=>p.id)};
  }

  window.checkPromises = async batch => {
    try {
      return await check(batch);
    } catch (error) {
      if (error instanceof InvalidReceipt) throw error;
      if (error.name === "NotSupportedError") throw new Error(unsupported);
      throw new Error("无法读取或核对受理签名，请下载原始文件并用命令行验证器复核。");
    }
  };
})();
