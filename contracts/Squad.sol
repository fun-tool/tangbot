pragma solidity 0.8.28;

interface IERC20 {
    function balanceOf(address) external view returns (uint256);
    function transfer(address to, uint256 value) external returns (bool);
    function approve(address spender, uint256 value) external returns (bool);
    function allowance(address owner, address spender) external view returns (uint256);
}

interface IArena {
    function joinGame() external;
    function joinGameWithRewards(uint256 arenaAmount) external;
    function entryFee() external view returns (uint256);
    function getStamina(address player) external view returns (uint256);
    function inQueue(address player) external view returns (bool);
    function isEligible(address player) external view returns (bool);
    function currentGameId() external view returns (uint64);
    function oldestUnsettledGameId() external view returns (uint64);
    function getWaitingCount() external view returns (uint256);
    function genesisUtcDay() external view returns (uint256);
    function winCaptainMining() external view returns (uint256);
    function token() external view returns (address);
    function lineageRegistry() external view returns (address);
    function rewardLedger() external view returns (address);
    function bannerLedger() external view returns (address);
    function lineageLedger() external view returns (address);
    function stipendLedger() external view returns (address);
    function sectLedger() external view returns (address);
}

interface IRegistry {
    function bind(uint8 sect, address master) external;
    function sectOf(address) external view returns (uint8);
    function masterOf(address) external view returns (address);
}

interface IRewardLedger {
    function claimArenaRewards() external;
    function arenaClaimableOf(address player) external view returns (uint256);
}

interface IBannerLedger {
    struct Row {
        uint256 bannerId;
        uint256 miningRights;
        uint256 releaseDays;
        uint256 activeDays;
        uint256 claimed;
        bool fullyReleased;
    }
    function bannerProgress(address player, uint256 offset, uint256 limit)
        external view returns (uint256 total, Row[] memory rows);
    function claimMiningRights() external;
    function bannerCountOf(address player) external view returns (uint256);
    function activeCountOf(address player) external view returns (uint256);
    function gamesPlayedOnDayOf(address player, uint256 day) external view returns (uint256);
    function claimedMiningRightsOf(address player) external view returns (uint256);
    function obtainedBannerCountByDayOf(address player, uint256 day) external view returns (uint256);
}

interface ILineageLedger {
    function claimLineageRewards() external returns (uint256);
    function lineageClaimableOf(address player) external view returns (uint256);
    function pendingLineageOf(address player) external view returns (uint256);
}

interface IStipendLedger {
    function claimStipend() external returns (uint256);
}

interface ISectLedger {
    function claimSectRewards() external;
    function sectClaimableOf(address player) external view returns (uint256);
}

contract Squad {
    IArena private immutable ARENA;
    IERC20 private immutable TOKEN;
    IERC20 private immutable GAS_TOKEN;
    IRegistry private immutable REGISTRY;
    IRewardLedger private immutable REWARD;
    IBannerLedger private immutable BANNER;
    ILineageLedger private immutable LINEAGE;
    IStipendLedger private immutable STIPEND;
    ISectLedger private immutable SECT;
    address private immutable MASTER;
    address private immutable IMPL;
    bytes32 private immutable DELEGATION_CODEHASH;

    uint256 private constant CLAIM_ARENA = 1;
    uint256 private constant CLAIM_MINING = 2;
    uint256 private constant CLAIM_LINEAGE = 4;
    uint256 private constant CLAIM_STIPEND = 8;
    uint256 private constant CLAIM_SECT = 16;
    uint256 private constant SWEEP_FT = 32;

    error NotMaster();
    error NotSelf();
    error ZeroAddress();
    error LengthMismatch();
    error TransferFailed();

    event Bound(uint256 count);
    event Played(uint256 entered, uint256 funded, bool short, uint256 day, uint256 gameId, uint256 waiting);
    event Harvested(uint256 count, uint256 total);
    event FTFunded(uint256 count, uint256 total);
    event GasSwept(uint256 total);

    modifier onlyMaster() {
        if (msg.sender != MASTER) revert NotMaster();
        _;
    }

    modifier onlySelf() {
        if (msg.sender != address(this) || address(this) != MASTER) revert NotSelf();
        _;
    }

    constructor(address arena, address gasToken, address master) {
        if (arena == address(0) || gasToken == address(0) || master == address(0)) revert ZeroAddress();
        if (msg.sender != master) revert NotMaster();
        ARENA = IArena(arena);
        GAS_TOKEN = IERC20(gasToken);
        MASTER = master;
        TOKEN = IERC20(IArena(arena).token());
        REGISTRY = IRegistry(IArena(arena).lineageRegistry());
        REWARD = IRewardLedger(IArena(arena).rewardLedger());
        BANNER = IBannerLedger(IArena(arena).bannerLedger());
        LINEAGE = ILineageLedger(IArena(arena).lineageLedger());
        STIPEND = IStipendLedger(IArena(arena).stipendLedger());
        SECT = ISectLedger(IArena(arena).sectLedger());
        IMPL = address(this);
        DELEGATION_CODEHASH = keccak256(abi.encodePacked(bytes3(0xef0100), address(this)));
    }

    function isDelegated(address who) private view returns (bool) {
        return who.codehash == DELEGATION_CODEHASH;
    }

    function _ours(address who) private view returns (bool) {
        return who == MASTER || isDelegated(who);
    }

    struct Roster {
        address first;
        uint96 count;
        mapping(address => uint256) link;
    }
    uint256 private constant PRESENT = 1 << 160;
    event RosterChanged(bool added, uint256 changed, uint256 count);

    function _roster() private view returns (Roster storage r) {
        bytes32 slot = keccak256(abi.encode(keccak256("tangbot.squad.roster.v1"), IMPL));
        assembly ("memory-safe") { r.slot := slot }
    }

    function isMember(address account) external view onlyMaster returns (bool) {
        return _roster().link[account] != 0;
    }

    function memberCount() external view onlyMaster returns (uint256) {
        return _roster().count;
    }

    function membersPage(address cursor, uint256 limit) external view onlyMaster returns (address[] memory page, address next) {
        if (limit == 0 || limit > 512) revert InvalidPlan();
        Roster storage r = _roster();
        next = cursor == address(0) ? r.first : cursor;
        page = new address[](limit);
        uint256 n;
        while (next != address(0) && n < limit) {
            uint256 entry = r.link[next];
            if (entry == 0) revert InvalidPlan();
            page[n++] = next;
            next = address(uint160(entry));
        }
        assembly ("memory-safe") { mstore(page, n) }
    }

    function memberBits(address[] calldata who) external view onlyMaster returns (uint256 members, uint256 delegated) {
        if (who.length > 256 || address(this) != MASTER) revert InvalidPlan();
        Roster storage r = _roster();
        for (uint256 i; i < who.length; ++i) {
            if (r.link[who[i]] != 0) members |= 1 << i;
            if (isDelegated(who[i])) delegated |= 1 << i;
        }
    }

    function _members(address[] calldata who) private view returns (uint256 mask) {
        if (who.length > 256) revert InvalidPlan();
        if (address(this) != MASTER) return 0;
        Roster storage r = _roster();
        for (uint256 i; i < who.length; ++i) {
            if (r.link[who[i]] != 0) mask |= 1 << i;
        }
    }

    function addMembers(address[] calldata who) external onlySelf returns (uint256 changed, uint256 left) {
        Roster storage r = _roster();
        address first = r.first;
        for (uint256 i; i < who.length; ++i) {
            address k = who[i];
            if (k == address(0) || r.link[k] != 0) continue;
            r.link[k] = PRESENT | uint160(first);
            first = k;
            ++changed;
        }
        if (changed != 0) {
            r.first = first;
            r.count += uint96(changed);
        }
        emit RosterChanged(true, changed, r.count);
        left = gasleft();
    }

    function removeMembers(address[] calldata who, address[] calldata prev)
        external onlySelf returns (uint256 changed, uint256 left)
    {
        if (who.length != prev.length) revert LengthMismatch();
        Roster storage r = _roster();
        address first = r.first;
        for (uint256 i; i < who.length; ++i) {
            address k = who[i];
            uint256 entry = r.link[k];
            if (entry == 0) revert InvalidPlan();
            address before = prev[i];
            if (before == address(0)) {
                if (first != k) revert InvalidPlan();
                first = address(uint160(entry));
            } else {
                if (r.link[before] != (PRESENT | uint160(k))) revert InvalidPlan();
                r.link[before] = entry;
            }
            delete r.link[k];
            ++changed;
        }
        r.first = first;
        r.count -= uint96(changed);
        emit RosterChanged(false, changed, r.count);
        left = gasleft();
    }

    function mJoin(uint256 fromRewards, uint256 due) external onlyMaster {
        if (due != 0 && !TOKEN.approve(address(ARENA), due)) revert TransferFailed();
        if (fromRewards != 0) ARENA.joinGameWithRewards(fromRewards);
        else ARENA.joinGame();
    }

    function mBind(uint8 sect, address master) external onlyMaster {
        if (master == address(0) || master == address(this) || sect >= 24) revert InvalidPlan();
        REGISTRY.bind(sect, master);
    }

    function mClaim(uint256 mask) external onlyMaster returns (uint256 sent) {
        if (mask & CLAIM_MINING != 0) BANNER.claimMiningRights();
        if (mask & CLAIM_STIPEND != 0) STIPEND.claimStipend();
        if (mask & CLAIM_ARENA != 0) REWARD.claimArenaRewards();
        if (mask & CLAIM_LINEAGE != 0) LINEAGE.claimLineageRewards();
        if (mask & CLAIM_SECT != 0) SECT.claimSectRewards();
        if (mask & SWEEP_FT != 0 && address(this) != MASTER) {
            sent = TOKEN.balanceOf(address(this));
            if (sent > 0 && !TOKEN.transfer(MASTER, sent)) revert TransferFailed();
        }
    }

    function mSweepGas(uint256 keep) external onlyMaster returns (uint256 sent) {
        if (address(this) == MASTER) return 0;
        uint256 bal = GAS_TOKEN.balanceOf(address(this));
        if (bal <= keep) return 0;
        sent = bal - keep;
        if (!GAS_TOKEN.transfer(MASTER, sent)) revert TransferFailed();
    }

    function bindSome(address[] calldata who, uint8[] calldata sects, address master)
        external
        onlySelf
        returns (uint256 done)
    {
        if (who.length != sects.length) revert LengthMismatch();
        if (master == address(0)) revert ZeroAddress();
        for (uint256 i = 0; i < who.length; ++i) {
            address k = who[i];
            if (k == MASTER || k == master || !isDelegated(k) || REGISTRY.masterOf(k) != address(0)) continue;
            try Squad(payable(k)).mBind(sects[i], master) {
                ++done;
            } catch {}
        }
        emit Bound(done);
    }

    function playSome(address[] calldata who, uint256 reserve)
        external
        onlySelf
        returns (uint256, uint256, bool, uint256, uint256)
    {
        return _play(who, reserve, today(), new uint64[](0));
    }

    function playTo(address[] calldata who, uint256 reserve, uint256 day, uint64[] calldata goals)
        external onlySelf returns (uint256, uint256, bool, uint256, uint256)
    {
        if (who.length != goals.length || day != today()) revert InvalidPlan();
        return _play(who, reserve, day, goals);
    }

    error InvalidPlan();

    function _play(address[] calldata who, uint256 reserve, uint256 day, uint64[] memory goals)
        private returns (uint256 entered, uint256 funded, bool short, uint256 left, uint256 pending)
    {
        uint256 prior = ARENA.currentGameId();
        Roster storage rset = _roster();
        uint256 fee = ARENA.entryFee();
        for (uint256 i = 0; i < who.length; ++i) {
            if (gasleft() < reserve) break;
            address k = who[i];
            if (rset.link[k] == 0 || !_ours(k) || !_canPlay(k)) continue;
            if (goals.length != 0 && BANNER.gamesPlayedOnDayOf(k, day) >= goals[i]) continue;
            uint256 r = REWARD.arenaClaimableOf(k);
            uint256 use = r < fee ? r : fee;
            uint256 need = fee - use;
            if (need != 0 && k != MASTER) {
                uint256 bal = TOKEN.balanceOf(k);
                if (bal < need) {
                    uint256 gap = need - bal;
                    if (TOKEN.balanceOf(MASTER) < gap) {
                        short = true;
                        continue;
                    }
                    if (!TOKEN.transfer(k, gap)) revert TransferFailed();
                    funded += gap;
                }
            }
            try Squad(payable(k)).mJoin(use, need) {
                ++entered;
            } catch {}
        }
        emit Played(entered, funded, short, day, ARENA.currentGameId(), ARENA.getWaitingCount());
        pending = _pending(prior);
        left = gasleft();
    }

    function _pending(uint256 lastGame) private view returns (uint256) {
        uint256 oldest = ARENA.oldestUnsettledGameId();
        return oldest > 0 && oldest <= lastGame ? lastGame - oldest + 1 : 0;
    }

    function _canPlay(address k) private view returns (bool) {
        return REGISTRY.masterOf(k) != address(0) && !ARENA.inQueue(k) && ARENA.getStamina(k) > 0;
    }

    function harvestSome(address[] calldata who, uint256[] calldata masks, uint256 reserve)
        external
        onlySelf
        returns (uint256 done, uint256 total, uint256 left, uint256 pending)
    {
        if (who.length != masks.length) revert LengthMismatch();
        for (uint256 i = 0; i < who.length; ++i) {
            if (gasleft() < reserve) break;
            address k = who[i];
            if (!_ours(k) || masks[i] == 0) continue;
            if (gasleft() <= 120_000) break;
            try Squad(payable(k)).mClaim{gas: gasleft() - 100_000}(masks[i]) returns (uint256 sent) {
                ++done;
                total += sent;
            } catch {}
        }
        emit Harvested(done, total);
        pending = _pending(ARENA.currentGameId());
        left = gasleft();
    }

    function fundFTSome(address[] calldata who, uint256 amountEach) external onlySelf returns (uint256 total) {
        Roster storage r = _roster();
        uint256 done;
        for (uint256 i = 0; i < who.length; ++i) {
            address k = who[i];
            if (k == MASTER || r.link[k] == 0 || !isDelegated(k)) continue;
            if (!TOKEN.transfer(k, amountEach)) revert TransferFailed();
            ++done;
            total += amountEach;
        }
        emit FTFunded(done, total);
    }

    function sweepGasSome(address[] calldata who, uint256 keep) external onlySelf returns (uint256 total) {
        for (uint256 i = 0; i < who.length; ++i) {
            address k = who[i];
            if (k == MASTER || !isDelegated(k)) continue;
            try Squad(payable(k)).mSweepGas(keep) returns (uint256 sent) {
                total += sent;
            } catch {}
        }
        emit GasSwept(total);
    }

    struct Pulse {
        uint256 wallet;
        uint256 rewards;
        uint256 lineage;
        uint256 lineagePending;
        uint256 sect;
        uint256 gas;
        uint256 stamina;
        uint256 gamesToday;
        uint256 banners;
        uint256 activeBanners;
        uint8 sectId;
        address master;
        bool inQueue;
        bool delegated;
        uint256 claimed;
        bool stipendCandidate;
        address delegatedTo;
        bool member;
    }

    function today() private view returns (uint256) {
        uint256 d = block.timestamp / 1 days;
        uint256 g = ARENA.genesisUtcDay();
        return d > g ? d - g : 0;
    }

    function _pulse(address who, uint256 day) private view returns (Pulse memory p) {
        p.wallet = TOKEN.balanceOf(who);
        p.rewards = REWARD.arenaClaimableOf(who);
        p.lineage = LINEAGE.lineageClaimableOf(who);
        p.lineagePending = LINEAGE.pendingLineageOf(who);
        p.sect = SECT.sectClaimableOf(who);
        p.gas = GAS_TOKEN.balanceOf(who);
        p.stamina = ARENA.getStamina(who);
        p.gamesToday = BANNER.gamesPlayedOnDayOf(who, day);
        p.banners = BANNER.bannerCountOf(who);
        p.activeBanners = BANNER.activeCountOf(who);
        p.master = REGISTRY.masterOf(who);
        p.sectId = REGISTRY.sectOf(who);
        p.inQueue = ARENA.inQueue(who);
        p.delegated = isDelegated(who);
        if (p.delegated) p.delegatedTo = IMPL;
        else if (who.code.length == 23) {
            bytes memory code = who.code;
            if (bytes3(code) == 0xef0100) p.delegatedTo = address(uint160(uint184(bytes23(code))));
        }
        if (p.banners != 0) {
            p.claimed = BANNER.claimedMiningRightsOf(who);
            p.stipendCandidate = day >= 2 && BANNER.obtainedBannerCountByDayOf(who, day - 2) > 0
                && BANNER.gamesPlayedOnDayOf(who, day - 2) >= 12 && BANNER.gamesPlayedOnDayOf(who, day - 1) >= 12;
        }
    }

    function pulses(address[] calldata who) external view onlyMaster returns (Pulse[] memory out) {
        uint256 day = today();
        uint256 members = _members(who);
        out = new Pulse[](who.length);
        for (uint256 i = 0; i < who.length; ++i) {
            out[i] = _pulse(who[i], day);
            out[i].member = members & (1 << i) != 0;
        }
    }

    function playState(address[] calldata who) external view onlyMaster returns (uint256[] memory out) {
        uint256 day = today();
        uint256 members = _members(who);
        out = new uint256[](who.length);
        for (uint256 i; i < who.length; ++i) {
            address a = who[i];
            out[i] = uint256(uint64(BANNER.gamesPlayedOnDayOf(a, day)))
                | (uint256(uint64(ARENA.getStamina(a))) << 64)
                | (isDelegated(a) ? 1 << 128 : 0)
                | (REGISTRY.masterOf(a) != address(0) ? 1 << 129 : 0)
                | (ARENA.inQueue(a) ? 1 << 130 : 0)
                | (((members >> i) & 1) << 131);
        }
    }

    struct FlagTotal {
        uint256 count;
        uint256 win;
        uint256 lose;
        uint256 winLive;
        uint256 loseLive;
        uint256 face;
    }

    function flagTotals(address[] calldata who, uint256[] calldata offsets, uint256[] calldata sizes)
        external view onlyMaster returns (FlagTotal[] memory out)
    {
        if (who.length > 48 || who.length != offsets.length || who.length != sizes.length) revert LengthMismatch();
        uint256 winFace = ARENA.winCaptainMining();
        out = new FlagTotal[](who.length);
        uint256 remaining = 250;
        for (uint256 i; i < who.length; ++i) {
            uint256 n = sizes[i];
            if (n == 0 || n > remaining) revert InvalidPlan();
            remaining -= n;
            FlagTotal memory s;
            for (uint256 offset; offset < n; offset += 50) {
                uint256 page = n - offset > 50 ? 50 : n - offset;
                (uint256 total, IBannerLedger.Row[] memory rows) =
                    BANNER.bannerProgress(who[i], offsets[i] + offset, page);
                if (rows.length != page) revert InvalidPlan();
                s.count = total;
                for (uint256 j; j < page; ++j) {
                    IBannerLedger.Row memory b = rows[j];
                    s.face += b.miningRights;
                    if (b.miningRights >= winFace) {
                        ++s.win;
                        if (!b.fullyReleased) ++s.winLive;
                    } else {
                        ++s.lose;
                        if (!b.fullyReleased) ++s.loseLive;
                    }
                }
            }
            out[i] = s;
        }
    }

    function overview()
        external
        view
        onlyMaster
        returns (
            uint256 gameId,
            uint256 oldestUnsettled,
            uint256 waiting,
            uint256 fee,
            uint256 day,
            uint256 masterFT,
            uint256 masterGas,
            uint256 chainTime,
            uint256 winFace
        )
    {
        gameId = ARENA.currentGameId();
        oldestUnsettled = ARENA.oldestUnsettledGameId();
        waiting = ARENA.getWaitingCount();
        fee = ARENA.entryFee();
        day = today();
        masterFT = TOKEN.balanceOf(MASTER);
        masterGas = GAS_TOKEN.balanceOf(MASTER);
        chainTime = block.timestamp;
        winFace = ARENA.winCaptainMining();
    }

    function config()
        external
        view
        onlyMaster
        returns (
            address arena,
            address token,
            address gasToken,
            address registry,
            address master,
            address impl
        )
    {
        return (address(ARENA), address(TOKEN), address(GAS_TOKEN), address(REGISTRY), MASTER, IMPL);
    }
}
