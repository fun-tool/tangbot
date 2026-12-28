"use strict";

// Anubis 6714 payout assumptions at block 22839517.
const TangMath = (() => {
  const fee = 90, seats = 24, base = 12, life = 60;
  const instant = (11 * 90.4 + 11 * 91.4 + 13 + 3) / seats;
  const loss = fee - instant;
  const perFlag = { win: 180 / life, lose: 90 / life };

  function capital(rounds, groups = 1) {
    if (!Number.isSafeInteger(rounds) || rounds < 1 || !Number.isSafeInteger(groups) || groups < 1)
      throw Error("局数和组数应为正整数");
    const lag = 2;
    const upfront = Math.min(rounds, Math.ceil(lag / groups));
    const first = rounds > upfront && lag % groups === 0 ? fee : 0;
    const captainGap = (fee - 13) + (fee - 3);
    const pooled = groups * (upfront * seats * fee + first + (rounds - upfront) * captainGap);
    return { independent: rounds * fee, table: rounds * fee * seats, pooled };
  }

  function forecast({ profile = [], full = false, role = "member", members = seats, gap = 0, lineage = true, extra = 0 } = {}) {
    if (!Number.isFinite(gap) || gap < 0 || !Number.isFinite(extra) || extra < 0) throw Error("请核对 FT 金额");
    const days = 365, result = [];
    const expire = Array.from({ length: days + life + 2 }, () => ({ win: 0, lose: 0 }));
    let win = 0, lose = 0;
    for (const row of profile) {
      if (!Number.isSafeInteger(row.remaining) || row.remaining < 1 || row.remaining > life ||
          ![row.win, row.lose].every((x) => Number.isSafeInteger(x) && x >= 0)) throw Error("旗龄数据错误");
      win += row.win;
      lose += row.lose;
      expire[row.remaining + 1].win += row.win;
      expire[row.remaining + 1].lose += row.lose;
    }
    if (!Number.isSafeInteger(members) || members < 1) throw Error("参赛人数错误");
    const rate = { member: 0.36, master: 0.36 + 23 * 0.12, team: 0.36 + (members - 1) / members * 0.12 }[role];
    if (!Number.isFinite(rate)) throw Error("账号类型错误");
    let daily = null, cumulative = null, total = -gap, low = total, lowDay = 0;
    let earnedYesterday = 0, added = 0;
    for (let d = 1; d <= days; d++) {
      win = Math.max(0, win - expire[d].win);
      lose = Math.max(0, lose - expire[d].lose);
      const games = full ? base + Math.floor((Math.sqrt(256 * (win + lose)) + 10) / 20) : base;
      const mining = earnedYesterday;
      const family = d > 2 && lineage ? result[d - 3].games * rate : 0;
      const net = -games * loss + mining + family + extra;
      total += net;
      if (net > 1e-8 && daily === null) daily = d;
      if (total > 1e-8 && cumulative === null) cumulative = d;
      if (total < low) { low = total; lowDay = d; }
      earnedYesterday = win * perFlag.win + lose * perFlag.lose;
      const gain = games / seats;
      added += 2 * gain;
      result.push({ day: d, games, win, lose, added, mining, net, total });
      // A new banner starts accruing on day d+1 and pays from d+2 through d+61.
      win += gain;
      lose += gain;
      expire[d + life + 1].win += gain;
      expire[d + life + 1].lose += gain;
    }
    return { daily, cumulative, low, lowDay, result };
  }
  // Daily mining and referral payouts are available for entries the following day.
  function teamBudget({ full = true, lineage = true, extra = 0 } = {}, groups = 1) {
    const members = groups * seats;
    const team = forecast({ role: "team", members, full, lineage, extra });
    let previous = 0, peak = null;
    for (const row of team.result) {
      const deficit = Math.round(-previous * members * 100) / 100;
      const working = capital(row.games, groups).pooled;
      const amount = deficit + working;
      if (!peak || peak.amount < amount)
        peak = { amount, day: row.day, deficit, working };
      if (row.day === team.cumulative) break;
      previous = row.total;
    }
    return { ...peak, team };
  }

  function capacity(total, options = {}) {
    if (!Number.isSafeInteger(total) || total < 0) throw Error("请用非负整数填写预算");
    let groups = 0, upper = Math.floor(total / (seats * fee)) + 1;
    let plan = null, next = null;
    while (upper - groups > 1) {
      const mid = Math.floor((groups + upper) / 2);
      const candidate = teamBudget(options, mid);
      if (candidate.amount <= total) {
        groups = mid;
        plan = candidate;
      } else {
        upper = mid;
        next = candidate;
      }
    }
    const accounts = groups * seats;
    if (!next) next = teamBudget(options, upper);
    return { groups, accounts, subs: Math.max(0, accounts - 1), left: total - (plan?.amount ?? 0), plan, next };
  }
  return { forecast, capital, capacity };
})();
