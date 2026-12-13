"use strict";

window.Pino = (() => {
  const local = document.querySelector('meta[name="pinomarket-mode"]')?.content !== "archive";
  const escape = {"&":"&amp;", "<":"&lt;", ">":"&gt;", '"':"&quot;", "'":"&#39;"};
  const esc = text => String(text).replace(/[&<>"']/g, c=>escape[c]);
  function thumb(market) {
    if (market.tile < 0) return '<span class="thumb football" aria-hidden="true"></span>';
    return `<span class="thumb" aria-hidden="true" style="background-position:${market.tile % 3 * 50}% ${Math.floor(market.tile / 3)*50}%"></span>`;
  }
  async function copy(text) {
    try { await navigator.clipboard.writeText(text); return true; }
    catch { return false; }
  }
  async function request(path, body) {
    const response = await fetch(path, body ? {
      method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify(body)
    } : {});
    if (!response.ok) {
      const info = await response.json().catch(()=>null);
      throw new Error(info?.error || "无法获取试验信息，请刷新重试。");
    }
    return response.json();
  }
  function makeBatch(market, trial, run = null) {
    if (!market || trial?.market !== market.id || trial.price !== market.yes ||
        trial.nodes !== market.nodes || trial.peers?.length !== market.nodes ||
        trial.ordering !== "aion" || !/^[a-f0-9]{64}$/.test(trial.lockId) ||
        (run && !/^[a-f0-9]{32}$/.test(run.id))) {
      throw new Error("批次记录与市场不符，请重新核对网络清单。");
    }
    const base = run ? "./api/runs/"+run.id+"/artifacts/" : "./artifacts/markets/"+market.id+"/";
    return {...trial, source:run ? "local" : "archive", runId:run?.id || null,
      node:run?.node || null, startedAt:run?.startedAt || null,
      proof:base+"alice-proof.json", manifest:base+"manifest.json"};
  }
  async function data() {
    const [markets, archive, runs] = await Promise.all([
      request("./markets.json"), request("./api/market-evidence.json"),
      local ? request("./api/market-runs.json") : []
    ]);
    const batches = runs.map(run=>makeBatch(markets.find(m=>m.id===run.market),run.evidence,run));
    for (const market of markets) batches.push(makeBatch(market,archive[market.id]));
    return {markets,batches,local};
  }
  return {data, local, makeBatch, request, esc, thumb, copy};
})();
