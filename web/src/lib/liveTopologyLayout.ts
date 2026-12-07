// liveTopologyLayout.ts — 拓扑布局（纯函数，2026-10-17 改版：上→下 + 网关核心整体；
// 2026-11-20 C 方案轮：大方块高度帽 320→204、provider 行 0.85→0.80、
// 内部带模型改「缎带 / 组区 / 图例」三段）
//
// 四层自上而下：客户端 → **网关核心大方块** → 供应端节点 → 模型。
// 网关核心不是一个圆点，而是横跨中段的一个大矩形；主链路模块实线、
// 旁路模块虚线（承 GATEWAY_BRANCH_MODULES 的语义）。
//
// **必须确定性**：同输入同输出 —— 每次刷新节点乱跳，运维没法形成肌肉记忆，
// 且所有「节点在第几行」的断言失效。抖动来自 id 的稳定哈希，不用 Math.random()。

import {
  GATEWAY_CORE_ID,
  TOPO_COLUMNS,
  type GatewayCoreBox,
  type GatewayLane,
  type TopoColumn,
  type TopoEdge,
  type TopoLayout,
  type TopoLayoutEdge,
  type TopoLayoutNode,
  type TopoNode,
} from '../types/liveTopology'

export interface LayoutInput {
  nodes: readonly TopoNode[]
  edges: readonly TopoEdge[]
  width: number
  height: number
}

/** 节点卡尺寸。导出给判据用：重叠这类断言必须与布局共享同一份尺寸，
 *  否则测试里写死一个数字，布局一改就变成「测的不是它」。 */
/** 节点卡**最大**尺寸（导出给判据用：重叠/越界这类断言必须与布局共享同一份数字，
 *  否则测试里写死一个值，布局一改就变成「测的不是它」）。 */
/** 2026-12-08 第二阶段优化：150 → 110（收窄两侧列宽，让中间显示更多完整信息）。 */
export const NODE_W = 110
/** 节点卡高度：2026-11-23 从 42 提升到 56，增强模型层视觉占比，
 *  使节点更醒目易读（+33%高度）。 */
export const NODE_H = 56
/** 窄屏下卡片收缩到这个宽度以下就不再缩了（再窄文字就不可读了）。 */
/** 2026-12-08 第二阶段优化：104 → 85（配合最大宽度收窄）。 */
export const NODE_W_MIN = 85
/** 卡片之间至少留这么宽，否则视觉上就是「挤成一坨」。 */
export const NODE_GAP = 12
/** 画布左右各留的白边。 */
const SIDE_PAD = 12

/**
 * 布局宽度的**下限**，只用于兜住「容器为 0」这种退化输入。
 *
 * 早先这里是 640，于是窄屏（容器 456px）时布局仍按 640 排布，而
 * `.topo-canvas` 是 `overflow:hidden` —— 右侧 113px 直接被裁掉，
 * 大方块右边和每行最后几张卡永远看不见。**下限不能大于容器**，
 * 否则「多画出来的那部分」不是信息，是丢信息。
 */
export const MIN_LAYOUT_WIDTH = 320

/**
 * 布局高度的**下限**，只用于兜住「容器比它矮」的输入。
 *
 * ★ 2026-11-23 第十六轮修正：**480 → 560**。
 * ★ 原值 480 是**老算法时代的遗留**（当时 ROW_GAP=80、大方块较矮）⇒
 * ★ 第十五轮重构（从上往下排布）后布局的真实需求高度变成 **546px**
 * ★ （实测：h≤545 一律溢出，h=545 时最下沿节点卡底边 = 546px）⇒
 * ★ 而兜底值仍写 480 ⇒ ⇒ **兜底值本身排不下** ⇒ ⇒ 「把 1~480 抬到 480」
 * ★ 抬完还是溢出 ⇒ ⇒ 而 481~545 又不会被抬 ⇒ ⇒ **整段 480~545 直接溢出**。
 * 
 * ★ 2026-11-23 第十七轮调整：**560 → 660**（用户要求增加 100px）。
 * ★ 2026-11-23 第十八轮调整：**660 → 760**（用户反馈客户端与网关核心间隔太近）。
 * ★ 2026-11-23 第十九轮调整：**760 → 820**（增加间距：客户端↔网关核心 40px，网关核心↔模型 120px）。
 * ★★ 取 **820**（= 画布 CSS 的 `min-height`，★ 两处真源必须相等）：
 * ★★   · ≥ 实测最小需求（估算约 617px）⇒ 任何输入高度都被抬到「排得下」的高度 ⇒ 不溢出；
 * ★★   · ≤ 画布 CSS 下限 820 ⇒ 不大于容器 ⇒ 不会「多画出来的那部分被裁」。
 * ★★ 与 `MIN_LAYOUT_WIDTH` 的教训同一条：**下限不能大于容器，多画的不是信息是丢信息**；
 * ★★ 而这里还多一条：**下限不能小于布局的真实需求，否则兜底等于没兜**。
 * ★★ ⇒ 本值与布局算法的关系由 `liveTopologyLayout.test.ts` **双向锁死**：
 * ★★   下限 ≥ 实测最小可行高度（防「兜底无效」）且 ≤ 它 + 余量（防「下限过高」）。
 */
export const MIN_LAYOUT_HEIGHT = 820

/**
 * 该宽度下能摊下多少张卡，**以及每张卡该有多宽**。
 *
 * 为什么必须一起算：卡宽固定 150 时，窄屏（456px 容器）连两张都放不下 ——
 * 槽位 141px < 需要的 162px。单纯「少画一张」解决不了：一张也会占 150px
 * 挡住旁边。所以窄屏要么让卡片变窄，要么改用纵向堆叠。前者更简单，
 * 且卡片上只有名称/副标题/计数，变窄后信息量不受影响（文字过长的走 ellipsis）。
 *
 * 返回 `visible` = 放得下的可见卡数（调用方再决定是否折叠剩下的）。
 */
export function fitRow(width: number, reservingFoldSlot: boolean): { visible: number; cardW: number; foldable: boolean } {
  // **先问「几张能放下满宽卡」**（inner = cards*cardW + (cards+1)*GAP），
  // 这个数就是我们要的 —— 卡片保持 150 可读，摊不下的才进折叠。
  // 只有连两张满宽卡都放不下时，才退到「窄卡多摆几张」。
  //
  // 早先直接从 maxCards=inner/NODE_W_MIN 往下枚举，于是 1440 被摊成
  // 12 张 105px 的窄卡 —— 张数上去了，可读性全丢，正是「多画了但看不见」。
  // **取舍原则：卡宽可读优先于张数。**
  const inner = Math.max(0, width - SIDE_PAD * 2)
  /**
   * 槽位模型：`inner = cards*cardW + (cards+1)*GAP`。
   * 反解：`cards = (inner + GAP) / (cardW + GAP)` —— 注意分子分母都要 **+GAP**，
   * 因为模型里卡宽和间隙各出现 cards 次、只有两端各多出一次 GAP。
   * 早先写成 `floor((inner + GAP)/(cardW + GAP))` 却让 slot 用另一个公式，
   * 两边不自洽 ⇒ slot 恒少一格，卡片全体重叠（判据当场变红）。
   */
  const countAt = (cardW: number) =>
    cardW >= NODE_W_MIN ? Math.floor((inner + NODE_GAP) / (cardW + NODE_GAP)) : 0

  /**
   * 返回「可见卡数」。折叠卡由调用方另外 +1，所以这里必须先验
   * **连折叠卡一起放得下、且留得出 NODE_GAP 间隙**：
   * 336px 时 2 张 150 卡能「塞下」（余量 0）但间隙只有 4px，卡片贴死。
   */
  const usable = (cardW: number): { visible: number; cardW: number; foldable: boolean } | null => {
    const total = countAt(cardW)
    if (total < 1) return null
    // 「塞得下」不等于「留得出间隙」：2 张 150 卡在 320px 里余量为 -16。
    if (inner - total * cardW - (total + 1) * NODE_GAP < 0) return null
    if (!reservingFoldSlot) return { visible: total, cardW, foldable: true }
    // 要折叠 ⇒ 至少得有两张卡的位置（1 可见 + 1 折叠）。只有 1 个槽位时
    // 「折叠」根本无处安放，必须报不可折叠 —— 早先这里照常返回 total=1，
    // 调用方据此又补了一张折叠卡，320px 下直接重叠（判据当场变红）。
    if (total < 2) return { visible: total, cardW, foldable: false }
    return { visible: total - 1, cardW, foldable: true }
  }

  // 先试满宽卡，再试最窄卡；都排不下就只能单张铺满（兜底）。
  // 注意：折叠模式下若某档返回 foldable=false，要**继续试下一档**而不是就地返回 ——
  // 320px 下满宽卡只有 1 个槽位（不可折叠），最窄卡才有 2 个（可折叠）。
  let plainFallback: { visible: number; cardW: number; foldable: boolean } | null = null
  for (const cardW of [NODE_W, NODE_W_MIN]) {
    const hit = usable(cardW)
    if (hit === null) continue
    if (!reservingFoldSlot || hit.foldable) return hit
    if (plainFallback === null) plainFallback = hit // 记下「不折叠也可行」的版本
  }
  return plainFallback ?? { visible: 1, cardW: Math.max(1, Math.min(NODE_W, inner)), foldable: false }
}
/**
 * 每层中心线的定位口径（2026-11-23 第十二轮实测取证后重写）。
 *
 * ★★★ **为什么不再用比例定位模型层与供应端层** ★★★
 * 2026-11-23 生产实测（CDP 实测，非推算）抓到的真相：
 *   · `/live` 的**画布实际只有 480px 高**（不是视口高度）——
 *     `.live-topology__body` 的栅格行 `minmax(min(320px,50vh),1fr)` 的 **1fr 吃不满**
 *     （父 `.live-topology` 的 `height:100%` 因父 `.main-body` 的 height 属性是
 *     auto 而**百分比解析失败** ⇒ 栅格容器高度按内容定 ⇒ 行只拿到下限 320px），
 *     画布靠 `min-height:480px` 撑出来、还被 stage 列裁掉 160px。
 *   · 于是按 480px 画布算比例：model 0.82 → 中心 394、provider 0.94 → 中心 451
 *     ⇒ 模型底边 422、供应端顶边 423 ⇒ **净间距 1px**（肉眼＝贴在一起）。
 *   ⇒ owner 连续三轮反馈「间隔太小」的真因就在这里：**不是比例没调对，
 *     而是比例在 480px 的画布里被压成了 1px**。
 *     （前几轮「846px 下 45px / 96px」的推算全部作废——那个高度从没出现过。）
 *
 * ★ **层间距是视觉设计量，不该随画布高度线性缩放** ⇒ 改成**固定像素**：
 *   供应端层贴底、模型层固定在它上方 ROW_GAP 处 ⇒ 任何画布高度下间距都一样。
 *   （顺带修掉「画布高 ⇒ 间距大」这个错觉：960px 画布上多出来的 480px
 *     不会变成层间距，只会变成大方块周围的空白。）
 *
 * 保留比例的只有**客户端层**（它贴顶，比例在任意高度下都合理）。
 */
const CLIENT_ROW_RATIO = 0.075

/**
 * 网关核心底边 ↔ 模型层卡片顶边的**固定净间距**（像素）。
 *
 * 2026-11-23 第十五轮：重新设计布局逻辑，从"供应端往上推"改为"网关核心往下排"。
 * 用户反馈增加间距后模型层反而顶到了网关核心，根因是旧逻辑中模型层从供应端往上推，
 * 间距增大时挤压了网关核心的空间。
 * 
 * 新逻辑：网关核心 → (ROW_GAP) → 模型层 → (MODEL_TO_PROVIDER_GAP) → 供应端
 * ROW_GAP 控制网关核心与模型层的间距（用户要求缩短为原来的一半，即 80px）
 * 2026-11-23 第十九轮：用户要求间隔至少 30+，从 80px 增加到 120px
 */
export const ROW_GAP = 120

/**
 * 模型层底边 ↔ 供应端卡片顶边的**固定净间距**（像素）。
 * 这是模型层与供应端层之间的间距，与网关核心无关。
 */
export const MODEL_TO_PROVIDER_GAP = 72


/** 画布底边到供应端卡片底边的留白（像素）。 */
const BOTTOM_PAD = 4

/**
 * 各层中心线（自上而下）。
 *
 * ★ 2026-11-23 第十五轮重构：改为"从上往下排布"，同时处理小画布超出问题。
 * 
 * 策略：优先保证网关核心与模型层的间距，如果画布太小导致供应端超出，
 * 则调整画布高度（通过视图的栅格行设置）或压缩间距。
 * 
 * ★ 最小所需高度（2026-11-23 第十六轮**实测订正**）：
 *   客户端(36) + 客户端到网关核心(8) + 网关核心(120~204) + ROW_GAP(80) +
 *   模型层(56) + MODEL_TO_PROVIDER_GAP(72) + 供应端层(56) + 底边留白(4)
 *   ≈ 36 + 8 + 120 + 80 + 56 + 72 + 56 + 4 = 432px（**这是老算法的估算值**）
 *   
 * ★ 2026-11-23 第十九轮调整间距：
 *   客户端(36) + 客户端到网关核心(40) + 网关核心(120~204) + ROW_GAP(120) +
 *   模型层(56) + MODEL_TO_PROVIDER_GAP(72) + 供应端层(56) + 底边留白(4)
 *   ≈ 36 + 40 + 120 + 120 + 56 + 72 + 56 + 4 = 504px（最小网关核心）
 *   到 36 + 40 + 204 + 120 + 56 + 72 + 56 + 4 = 588px（最大网关核心）
 *   
 *   ⇒ ⇒ **实测不是 432**：★ 按当前代码逐高度扫描，★ h ≤ 545 一律溢出
 *   ⇒ ⇒ （h=545 时最下沿节点卡底边 = 546px）⇒ ⇒ **真实最小需求 = 546px**
 *   ⇒ ⇒ 差额来自大方块按实际高度（可达 204）撑开后的下沿，★ 估算式没算它。
 *   ⇒ ⇒ `MIN_LAYOUT_HEIGHT` 已据此定为 **560**（= 画布 CSS 下限）。
 *   
 * 如果画布 < 546px，采用自适应策略：保持固定间距，但可能需要滚动。
 */
export function computeRowY(height: number, gatewayBox?: GatewayCoreBox): Record<TopoColumn, number> {
  const client = Math.round(height * CLIENT_ROW_RATIO)
  
  if (!gatewayBox) {
    // 第一次调用，只返回 client，其他层暂时用占位值
    return { client, gateway: 0, model: 0, provider: 0 }
  }
  
  // 网关核心大方块已计算，现在从它的底边往下排布模型层和供应端层
  const gatewayBottom = gatewayBox.y + gatewayBox.h
  // 模型层在网关核心底边下方 ROW_GAP 处
  const model = Math.round(gatewayBottom + ROW_GAP + NODE_H / 2)
  // 供应端在模型层底边下方 MODEL_TO_PROVIDER_GAP 处
  const provider = Math.round(model + NODE_H / 2 + MODEL_TO_PROVIDER_GAP + NODE_H / 2)
  
  // 检查供应端是否超出画布，如果超出，记录到 console（便于调试）
  const providerBottom = provider + NODE_H / 2 + BOTTOM_PAD
  if (providerBottom > height) {
    console.warn(`[Layout] 供应端超出画布: ${providerBottom}px > ${height}px, 需要 ${providerBottom}px 高度`)
  }
  
  return { client, gateway: Math.round(gatewayBox.y + gatewayBox.h / 2), model, provider }
}

/**
 * 网关核心大方块（2026-11-20 C 方案「分组瓦片」版）：
 * 标题带 + 流程缎带 + 四组瓦片（主体）+ 外框图例行。
 *
 * 高度是**夹出来的**，不是纯比例：按比例取高在超高画布（预览页实测
 * 1723px）会把大方块拉成 1000px+ 的空框 —— 内容只有 ~200px，其余全是
 * 空白，读图的人只会觉得「图坏了」。所以：
 *  - 上限 GATEWAY_BOX_MAX_H（内容紧包裹；窄画布四组折 2×2 用更高的帽）；
 *  - 下限不设（小画布按比例走，能多小是多小）；
 *  - 垂直位置在客户端行卡片底边与供应端行卡片顶边之间**居中**。
 *
 * 几何约束（判据钉死，见 liveTopologyLayout.test.ts「大方块与行重叠」）：
 *  - box 顶边必须在客户端行卡片**底边**之下（client rowY + NODE_H/2）；
 *  - box 底边必须在供应端行卡片**顶边**之上（provider rowY - NODE_H/2）；
 *  - 按节点卡而不是中心线判 —— 2026-10-17 轮 hRatio=0.42 压了 2px 的教训。
 */
const GATEWAY_BOX = { xRatio: 0.05, wRatio: 0.9, hRatio: 0.62 }
/** 大方块高度上限：C 方案内容紧包裹（缎带 22 + 组区 ~100 + 图例 16 + 边距）。 */
const GATEWAY_BOX_MAX_H = 204
/** 窄画布（<900px）四组整行横排芯片（组件按 box.w<900 同步切窄版 CSS）。
 *  帽按**生产实测**定：211 真数据插件名长且数量不定 ⇒ 窄版插件独立成行
 *  （≤2 行）+ 组行恒单行 ⇒ 内容 ≈ 头24+缎带26+插件行≤46+4×36+基础服务26
 *  ≈ 276 ⇒ 帽 288 留余量；仍比四带版 320 矮 32px+。 */
const GATEWAY_BOX_MAX_H_NARROW = 288
/** 窄/宽帽的分界宽度（与组件 is-narrow 判据同值，两边不许各写一个数）。 */
export const GATEWAY_NARROW_W = 900
/**
 * 大方块内部纵向三段（2026-11-20 C 方案）：流程缎带 → 四组瓦片区 → 图例行。
 * 占比按内容密度：组区（瓦片+扇出竖排）最高；缎带单行次之；图例行最矮。
 */
const GATEWAY_LANES: Array<{ lane: GatewayLane; ratio: number }> = [
  { lane: 'ribbon', ratio: 0.16 },
  { lane: 'groups', ratio: 0.7 },
  { lane: 'legend', ratio: 0.14 },
]
const GATEWAY_BOX_HEADER = 26
const GATEWAY_LANE_GAP = 6
const GATEWAY_BOX_PAD = 8

/** 稳定字符串哈希（FNV-1a 32bit）：只用于派生抖动，不用于安全。 */
export function stableHash(input: string): number {
  let hash = 0x811c9dc5
  for (let i = 0; i < input.length; i += 1) {
    hash ^= input.charCodeAt(i)
    hash = Math.imul(hash, 0x01000193) >>> 0
  }
  return hash >>> 0
}

/** 把 [min,max] 确定性抖动。 */
function jitter(id: string, salt: number, min: number, max: number): number {
  const unit = (stableHash(`${id}#${salt}`) % 1000) / 1000
  return min + unit * (max - min)
}

/** 计算网关核心大方块的几何（内部三段：缎带 / 组区 / 图例）。
 *
 * ★ 2026-11-23 第十五轮重构：简化逻辑，不再依赖模型层位置。
 * 网关核心大方块只需要知道客户端底边，然后按比例/上限计算自己的高度，
 * 从客户端底边下方开始放置。模型层和供应端层的位置由 computeRowY 根据
 * 网关核心大方块的底边计算。
 */
export function computeGatewayBox(
  width: number,
  height: number,
  clientRowY?: number,
): GatewayCoreBox {
  const client = clientRowY ?? Math.round(height * CLIENT_ROW_RATIO)
  const x = Math.round(width * GATEWAY_BOX.xRatio)
  const w = Math.round(width * GATEWAY_BOX.wRatio)
  
  // 高度：按比例计算，不超过内容紧包裹上限
  const maxH = w < GATEWAY_NARROW_W ? GATEWAY_BOX_MAX_H_NARROW : GATEWAY_BOX_MAX_H
  const proposedH = Math.round(height * GATEWAY_BOX.hRatio)
  const h = Math.max(120, Math.min(proposedH, maxH))
  
  // 位置：从客户端底边下方开始，留足够间隙
  // 2026-11-23 第十九轮：用户要求间隔至少 30+，从 8px 增加到 40px
  const clientBottom = Math.round(client + NODE_H / 2)
  const y = clientBottom + 40
  
  // 三带自标题带之下依次排布；带间留 GATEWAY_LANE_GAP。
  const innerTop = y + GATEWAY_BOX_PAD + GATEWAY_BOX_HEADER
  const innerBottom = y + h - GATEWAY_BOX_PAD
  const innerH = Math.max(0, innerBottom - innerTop - GATEWAY_LANE_GAP * (GATEWAY_LANES.length - 1))
  const lanes = [] as GatewayCoreBox['lanes']
  let cursor = innerTop
  for (const lane of GATEWAY_LANES) {
    const laneH = Math.round(innerH * lane.ratio)
    lanes.push({ lane: lane.lane, x, y: cursor, w, h: laneH })
    cursor += laneH + GATEWAY_LANE_GAP
  }
  return { x, y, w, h, lanes }
}

export function computeLayout(input: LayoutInput): TopoLayout {
  // 用容器真实宽度（只兜住退化输入），不再强行撑到 640 —— 见 MIN_LAYOUT_WIDTH。
  const width = Math.max(MIN_LAYOUT_WIDTH, Math.floor(input.width || 0))
  const height = Math.max(MIN_LAYOUT_HEIGHT, Math.floor(input.height || 0))
  
  // ★ 2026-11-23 第十五轮重构：先计算客户端行和网关核心大方块，
  //   然后根据网关核心大方块的底边计算模型层和供应端层。
  const client = Math.round(height * CLIENT_ROW_RATIO)
  const gateway = computeGatewayBox(width, height, client)
  const rows = computeRowY(height, gateway)

  const rowY = {} as Record<TopoColumn, number>
  for (const column of TOPO_COLUMNS) {
    rowY[column] = rows[column]
  }

  const laid: TopoLayoutNode[] = []
  /** 被折叠节点的原始 id → 所在层的折叠节点 id（链路改指过去，免得图看起来断线）。 */
  const foldedInto = new Map<string, string>()

  for (const column of TOPO_COLUMNS) {
    if (column === 'gateway') continue // 网关核心由大方块承载，不再是单个小节点
    const inLayer = input.nodes.filter((n) => n.column === column)
    if (!inLayer.length) continue
    const ordered = [...inLayer].sort((a, b) => b.metric.requests - a.metric.requests || a.id.localeCompare(b.id))
    // 放得下就照常画；放不下先试「折叠一位」，**连折叠位都放不下就彻底不折叠**
    // —— 那样做只会把折叠节点挤出右边界（320px 容器实测：右缘 345 > 320）。
    const plain = fitRow(width, false)
    let { visible, cardW } = plain
    let needsFold = ordered.length > plain.visible
    if (needsFold) {
      const folded = fitRow(width, true)
      // `foldable=false` 表示「折叠卡会贴死/越界」⇒ 宁可只画几张，不越界。
      if (folded.foldable) {
        visible = folded.visible
        cardW = folded.cardW
      } else {
        needsFold = false
      }
    }
    const cap = Math.min(ordered.length, visible)
    const shown = ordered.slice(0, cap)
    const hidden = needsFold ? ordered.slice(cap) : []
    const rowNodes = shown.length > 0 ? shown : ordered.slice(0, 1)

    const inner = width - SIDE_PAD * 2
    // 卡片总数 = 可见卡 + (折叠节点?1:0)。
    // **间距必须与 fitRow 同一套槽位模型**：`inner = cards*cardW + (cards+1)*GAP`
    // ⇒ `gap = (inner - cards*cardW) / (cards+1)`。
    // 早先把分母写成 cards 再减一次 GAP ⇒ slot 恒少一格，卡片全体重叠
    // （1440 下最右缘只有 282 而非 1416）。
    // 折叠节点取**最后一格** —— 早先让它取 `slot * rowNodes.length`，
    // 那正是最后一张可见卡的位置，「其他 N」压在真节点上（480 下 x 都是 164）。
    const cards = rowNodes.length + (hidden.length ? 1 : 0)
    const gap = (inner - cards * cardW) / (cards + 1)
    // 步进 = 卡宽 + 间隙。上面算出的 gap 只是**间隙**，步进必须自己加上卡宽 ——
    // 早先直接拿 gap 当步长用，于是每张卡只前进「间隙」那么点，8 张卡
    // 挤在 354px 里全体重叠（1440 实测最右缘 354 而非 1416）。
    const step = cardW + gap
    rowNodes.forEach((node, index) => {
      // 抖动**先扣掉保底间隙再在余量里取**：相邻两卡抖动差最多 2×amp，
      // 要让「gap - 2×amp」仍 ≥ NODE_GAP。
      // 早先写成 `(gap - NODE_GAP)/2` 只挡住了一半（560px 实测只剩 4px），
      // 而且 gap 本身可能已小于 NODE_GAP（fitRow 只保证不放不下，不保证余量）。
      const amp = Math.max(0, Math.min(8, step / 8, (gap - NODE_GAP) / 2))
      const jitterX = rowNodes.length > 1 && amp > 0 ? jitter(node.id, 1, -amp, amp) : 0
      const jitterY = rowNodes.length > 1 ? jitter(node.id, 2, -Math.min(4, Math.max(0, gap / 2)), Math.min(4, Math.max(0, gap / 2))) : 0
      laid.push({
        ...node,
        w: cardW,
        h: NODE_H,
        x: Math.round(SIDE_PAD + gap + step * index + jitterX),
        y: Math.round(rowY[column] - NODE_H / 2 + jitterY),
      })
    })

    if (hidden.length) {
      const aggId = `${column}:folded:${ordered.length}`
      // 标签用**被折叠的请求量**，不是节点个数。
      // 早先写 `+${hidden.length}`（节点数）⇒ 同一份数据在 1440 显示「无折叠」、
      // 480 显示「+7」，用户会以为**流量在变**，而实际只是屏幕窄。
      // 请求量与宽度无关，折叠前后守恒 —— 这才是用户要的那个数。
      const hiddenRequests = hidden.reduce((s, n) => s + n.metric.requests, 0)
      const agg: TopoLayoutNode = {
        id: aggId,
        column,
        label: `+${hiddenRequests}`,
        sub: column,
        health: 'unknown',
        live: false,
        isAggregate: true,
        metric: {
          requests: 0, success: 0, failure: 0, tokens: 0, inFlight: 0,
        },
        w: cardW,
        h: NODE_H,
        x: Math.round(SIDE_PAD + gap + step * (cards - 1)),
        y: Math.round(rowY[column] - NODE_H / 2),
      }
      for (const n of hidden) {
        foldedInto.set(n.id, aggId)
        agg.metric.requests += n.metric.requests
        agg.metric.success += n.metric.success
        agg.metric.failure += n.metric.failure
        agg.metric.tokens += n.metric.tokens
        agg.metric.inFlight += n.metric.inFlight
      }
      // sub 说明「+N 是请求量、括号里是节点数」，避免让人猜单位。
      // 不用中文：硬编码中文会推高 i18n 棘轮（5757/5529），而为了这一行
      // 去开 8 语言词条不值得。用符号表达单位即可，图标层另有 tooltip。
      agg.sub = `(${hidden.length} items)`
      laid.push(agg)
    }
  }

  const byId = new Map<string, TopoLayoutNode>(laid.map((n) => [n.id, n]))
  // ★ 2026-10-18 修复「客户端对网关核心没有连线」：gateway:core 不进 laid
  //（卡片由 GatewayCoreBox 大方块渲染），但**必须进 byId** —— 否则所有
  // `client→gateway:core`、`gateway:core→provider` 边在下面 `if (!a || !b)
  // continue` 处被静默丢弃，图上只剩 provider→model 一段（上游真实缺陷，
  // owner 在 2026-10-18 轮报告）。合成节点矩形 = 大方块整体，让边锚到
  // 方块的顶边/底边而不是中心。
  byId.set(GATEWAY_CORE_ID, {
    id: GATEWAY_CORE_ID,
    column: 'gateway',
    label: 'gateway',
    health: 'healthy',
    live: true,
    metric: { requests: 0, success: 0, failure: 0, tokens: 0, inFlight: 0 },
    x: gateway.x,
    y: gateway.y,
    w: gateway.w,
    h: gateway.h,
  })
  const edgeByKey = new Map<string, TopoLayoutEdge>()
  for (const edge of input.edges) {
    // 被折叠的节点：链路改指折叠节点，保持连通；两端都折叠到同一个就成自环，丢掉。
    const from = foldedInto.get(edge.from) ?? edge.from
    const to = foldedInto.get(edge.to) ?? edge.to
    if (from === to) continue
    const a = byId.get(from)
    const b = byId.get(to)
    if (!a || !b) continue
    const key = `${from}->${to}`
    const existing = edgeByKey.get(key)
    // 多条链路折叠后可能合并成同一条，取请求数之和而不是让后者盖掉前者。
    if (existing) {
      existing.requests += edge.requests
      existing.failure += edge.failure
      if (!existing.protocolCounts && edge.protocolCounts) existing.protocolCounts = { ...edge.protocolCounts }
      else if (edge.protocolCounts) {
        for (const [proto, n] of Object.entries(edge.protocolCounts)) {
          existing.protocolCounts![proto] = (existing.protocolCounts![proto] ?? 0) + n
        }
      }
      existing.lastStatus = edge.lastStatus ?? existing.lastStatus
      if (typeof edge.lastLatencyMs === 'number') existing.lastLatencyMs = edge.lastLatencyMs
      // 记下这条被并进来的原始 id，否则折叠后高亮找不到它
      existing.sourceIds.push(edge.id)
      continue
    }
    // 纵向流程：客户端/供应端 → 模型/网关 走下边；反之走上边。
    const downward = a.y <= b.y
    const y1 = downward ? a.y + a.h : a.y
    const y2 = downward ? b.y : b.y + b.h
    // 与网关大方块相连的边：锚点沿方块顶/底边**散开**（按对端 x 收进方块
    // 水平范围 + 确定性抖动），而不是全部挤到方块中心 —— 中心汇聚会让
    // 多客户端/多供应端时图退化成一束麻线。
    const anchorX = (self: TopoLayoutNode, other: TopoLayoutNode, edgeKey: string): number => {
      if (self.id !== GATEWAY_CORE_ID) return self.x + self.w / 2
      const inset = 28
      const clamped = Math.max(self.x + inset, Math.min(self.x + self.w - inset, other.x + other.w / 2))
      return clamped + jitter(edgeKey, 4, -10, 10)
    }
    const x1 = anchorX(a, b, key)
    const x2 = anchorX(b, a, key)
    const midY = (y1 + y2) / 2
    const bow = jitter(key, 3, -14, 14)
    edgeByKey.set(key, {
      ...edge,
      id: key,
      from,
      to,
      // 折叠后布局边的 id 可能与原始 id 不同，高亮要能按原始 id 命中
      sourceIds: [edge.id],
      path: [
        { x: x1, y: y1 },
        { x: x1 + bow, y: midY },
        { x: x2 + bow * 0.4, y: midY },
        { x: x2, y: y2 },
      ],
    })
  }

  return { nodes: laid, edges: [...edgeByKey.values()], width, height, rowY, gateway }
}

/**
 * 高亮判定：一条布局边是否落在高亮集合里。
 *
 * 必须同时看**布局边 id** 与其**原始** id（`sourceIds`）：窄屏折叠后布局边
 * id 变成 `client:x->model:folded:8`，而视图 `edgePathFor` 产出的是原始
 * `client:x->model:deepseek-chat`。只比 id 的话，折叠一发生高亮就静默失效
 * （用户点了面板条目，图上却没有任何反应）。
 *
 * 抽成纯函数是因为 Canvas 在 jsdom 里拿不到 context，直接测组件测不到这层。
 */
export function isEdgeHighlighted(
  highlight: ReadonlySet<string>,
  edgeId: string,
  sourceIds?: readonly string[],
): boolean {
  if (highlight.has(edgeId)) return true
  return !!sourceIds?.some((s) => highlight.has(s))
}

/** 边粗细（px）：按窗口内请求数对数映射，上限 5px。
 *  0 请求 → 0.8px 的中性细线（**不是**红色：没流量≠故障）。 */
export function edgeWidth(requests: number): number {
  if (requests <= 0) return 0.8
  return Math.min(5, 0.8 + Math.log10(requests + 1) * 1.6)
}

/**
 * 三次贝塞尔路径上的点（lateral = 垂直于弦向的横向散开）。
 * 画布粒子与协议 chip 的定位**必须共用这一份实现** —— 各写一份
 * 必然在某次调整 path 形状后分叉（chip 漂到线外）。
 */
export function bezierPoint(
  path: Array<{ x: number; y: number }>,
  t: number,
  lateral: number,
): { x: number; y: number } {
  const [p0, p1, p2, p3] = path
  const u = 1 - t
  const x = u * u * u * p0.x + 3 * u * u * t * p1.x + 3 * u * t * t * p2.x + t * t * t * p3.x
  const y = u * u * u * p0.y + 3 * u * u * t * p1.y + 3 * u * t * t * p2.y + t * t * t * p3.y
  const nx = p3.y - p0.y
  const ny = -(p3.x - p0.x)
  const norm = Math.hypot(nx, ny) || 1
  const spread = Math.sin(Math.PI * t) * lateral * 7
  return { x: x + (nx / norm) * spread, y: y + (ny / norm) * spread }
}

/** 粒子大小（半径 px）：按该请求 token 量分 3 档；无 token 走中档。 */
export function particleRadius(totalTokens: number | null | undefined): number {
  if (!totalTokens || totalTokens <= 0) return 3
  if (totalTokens < 500) return 2.4
  if (totalTokens < 4000) return 3.4
  return 4.6
}
