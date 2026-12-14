import type { AgentKey, Channel, ChannelCapabilities } from '../ports/channel.js';
import { createAcpChannel } from './acp/channel.js';
import { createClipboardChannel } from './clipboard.js';
import { createDshWebChannel } from './dsh-web/index.js';

/**
 * 通道注册表：每个 agent 一条主通道 + 一条剪贴板降级。
 *
 * 降级不是异常路径而是常态——ACP 进程可能没装、没登录、崩溃，任何情况下
 * 用户都应该还能把文本拿到手（剪贴板）。所以 resolve 永远不会返回 null。
 */

const AGENTS: readonly AgentKey[] = ['workbuddy', 'dsh', 'datalens'];

export interface RegistryOptions {
  readonly cwd: string;
  readonly enableAcp: boolean;
  readonly acpCommand?: string | undefined;
  /** dsh Web 通道监听端口；默认 3081，避开桌面端常用的 3080 */
  readonly dshPort?: number | undefined;
  /** 复用已在运行的 dsh 实例时直接给 token */
  readonly dshToken?: string | undefined;
}

export interface ChannelSummary {
  readonly agent: AgentKey;
  readonly kind: string;
  readonly capabilities: ChannelCapabilities;
}

export interface ChannelRegistry {
  resolve(agent: AgentKey): Channel;
  /** 明确的降级通道：主通道投递失败时由调用方回退到它 */
  fallback(agent: AgentKey): Channel;
  describe(): readonly ChannelSummary[];
  closeAll(): Promise<void>;
}

export function createChannelRegistry(options: RegistryOptions): ChannelRegistry {
  const primary = new Map<AgentKey, Channel>();
  const degraded = new Map<AgentKey, Channel>();

  for (const agent of AGENTS) {
    degraded.set(agent, createClipboardChannel(agent));
  }

  if (options.enableAcp) {
    // WorkBuddy：CLI 自带 --acp 开关，进程本身就是 ACP server
    primary.set(
      'workbuddy',
      createAcpChannel({
        agent: 'workbuddy',
        cwd: options.cwd,
        command: options.acpCommand ?? 'codebuddy',
        args: ['--acp'],
      }),
    );
    // dsh：走它的本地 Web API（`POST /api/session/prompt`），写进和桌面端同一份会话。
    // ACP 起的是独立运行时，桌面端看不到，所以这里不用 ACP。
    primary.set(
      'dsh',
      createDshWebChannel({
        cwd: options.cwd,
        ...(options.dshPort === undefined ? {} : { port: options.dshPort }),
        ...(options.dshToken === undefined ? {} : { token: options.dshToken }),
      }),
    );
  }

  return {
    resolve(agent: AgentKey): Channel {
      const channel = primary.get(agent);
      if (channel !== undefined) return channel;
      return degraded.get(agent) ?? createClipboardChannel(agent);
    },

    fallback(agent: AgentKey): Channel {
      return degraded.get(agent) ?? createClipboardChannel(agent);
    },

    describe(): readonly ChannelSummary[] {
      return AGENTS.map((agent) => {
        const channel = primary.get(agent) ?? degraded.get(agent) ?? createClipboardChannel(agent);
        return { agent, kind: channel.kind, capabilities: channel.capabilities() };
      });
    },

    async closeAll(): Promise<void> {
      for (const channel of primary.values()) {
        try {
          await channel.close();
        } catch {
          /* 关闭失败不影响进程退出 */
        }
      }
    },
  };
}
