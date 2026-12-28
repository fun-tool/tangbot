"use strict";

const SectPlanner = (() => {
  const names = "长孙无忌 杜如晦 魏征 房玄龄 高士廉 萧瑀 虞世南 刘政会 唐俭 张公谨 李靖 李勣 李孝恭 尉迟敬德 段志玄 刘弘基 屈突通 殷开山 柴绍 长孙顺德 张亮 侯君集 程知节 秦琼".split(" ");
  const modes = { balanced: "平均分配", fixed: "指定宗门", random: "随机分配" };

  function draw(n) {
    const result = [];
    const bytes = new Uint8Array(Math.min(n + 16, 4096));
    const limit = Math.floor(256 / names.length) * names.length;
    while (result.length < n) {
      crypto.getRandomValues(bytes);
      for (const value of bytes) {
        if (value < limit) result.push(value % names.length);
        if (result.length === n) break;
      }
    }
    return result;
  }

  function plan(mode, candidates, accounts, fixed) {
    let ids;
    if (mode === "balanced") {
      const counts = names.map(() => 0);
      for (const row of accounts) {
        if (row.bound && names[row.sect]) counts[row.sect]++;
      }
      const order = names.map((_, i) => i).sort((a, b) => counts[a] - counts[b] || a - b);
      ids = candidates.map((_, i) => order[i % names.length]);
    } else if (mode === "fixed") {
      if (!Number.isInteger(fixed) || !names[fixed]) throw Error("请先指定宗门");
      ids = candidates.map(() => fixed);
    } else if (mode === "random") {
      ids = draw(candidates.length);
    } else throw Error("请选择宗门分配方式");
    return { mode, assignments: candidates.map((r, i) => ({ address: r.who, sect: ids[i] })) };
  }

  return { names, modes, plan, draw };
})();
