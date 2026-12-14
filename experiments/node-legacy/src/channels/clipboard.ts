import type { AgentKey, Channel, ChannelCapabilities, SendInput, SendResult } from '../ports/channel.js';

/**
 * 剪贴板降级通道。
 *
 * 它不是「发送」——只是把文本交给用户，由用户自己粘贴。因此 `send` 返回
 * `accepted: false` 且 `send` 能力声明为 false，调用方据此走「复制 + 提示」。
 */
export function createClipboardChannel(agent: AgentKey): Channel {
  const capabilities: ChannelCapabilities = { send: false, stream: false, cancel: false };

  return {
    kind: 'clipboard',
    agent,
    capabilities: () => capabilities,
    async send(input: SendInput): Promise<SendResult> {
      return {
        mode: 'clipboard',
        accepted: false,
        sessionId: null,
        chars: input.text.length,
      };
    },
    async close() {
      /* 无资源 */
    },
  };
}
