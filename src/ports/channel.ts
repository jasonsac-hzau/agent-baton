/**
 * 发送通道抽象。
 *
 * 与 `ports/adapter.ts` 的区别：adapter 是「把事实注入项目文件」的读取/托管接口，
 * channel 是「跟一个正在运行的会话说一句话」的写入接口。两者语义不同，不合并。
 *
 * 通道必须**如实声明能力**：宁可声明 send=false 让调用方降级，也不要留一条
 * 会破坏目标编辑器状态的路径（ADR-016 的教训）。
 */

export type AgentKey = 'workbuddy' | 'dsh' | 'datalens';

export const AGENT_KEYS: readonly AgentKey[] = ['workbuddy', 'dsh', 'datalens'];

export function isAgentKey(value: string): value is AgentKey {
  return (AGENT_KEYS as readonly string[]).includes(value);
}

export type ChannelKind = 'acp' | 'pty' | 'web' | 'clipboard';

export interface ChannelCapabilities {
  /** 能否由程序直接投递到目标 agent */
  readonly send: boolean;
  /** 能否回流式事件（acp 有，clipboard 没有） */
  readonly stream: boolean;
  /** 能否中断正在执行的一轮 */
  readonly cancel: boolean;
}

export interface SendInput {
  readonly agent: AgentKey;
  readonly text: string;
  readonly submit: boolean;
  /** 指定会话 id（任务线程）；不传则新建 */
  readonly sessionId?: string | undefined;
}

export interface SendResult {
  readonly mode: ChannelKind;
  /** true 表示已真正投递；clipboard 降级时为 false，调用方据此提示用户粘贴 */
  readonly accepted: boolean;
  readonly sessionId: string | null;
  readonly chars: number;
}

export type ChannelEventKind = 'status' | 'delta' | 'done' | 'error';

export interface ChannelEvent {
  readonly kind: ChannelEventKind;
  readonly agent: AgentKey;
  readonly sessionId: string | null;
  readonly at: string;
  readonly text?: string | undefined;
  readonly detail?: unknown;
}

export interface Channel {
  readonly kind: ChannelKind;
  readonly agent: AgentKey;
  capabilities(): ChannelCapabilities;
  send(input: SendInput): Promise<SendResult>;
  /** 可选：流式事件订阅，返回取消订阅函数 */
  subscribe?(listener: (event: ChannelEvent) => void): () => void;
  /** 可选：中断正在执行的一轮。声明 capabilities().cancel 为 true 就必须实现 */
  cancel?(): Promise<void>;
  close(): Promise<void>;
}

export function isSendingCapable(channel: Channel): boolean {
  return channel.capabilities().send;
}
