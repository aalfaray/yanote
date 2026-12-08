import type { ChatProvider } from '../../types/desktop';
import claudeLogo from '../../assets/agents/claude.png';
import codexLogo from '../../assets/agents/codex.png';
import antigravityLogo from '../../assets/agents/antigravity.png';
import { PROVIDER_LABELS } from '../../lib/chatBackends';

const LOGOS: Record<ChatProvider, string> = { claude: claudeLogo, codex: codexLogo, antigravity: antigravityLogo };

/** Each agent's own logo (Claude, Codex, Antigravity/Gemini). Codex's is black: it turns white in dark mode. */
export function AgentLogo({ provider = 'claude', size = 12, className = '' }: { provider?: ChatProvider; size?: number; className?: string }) {
  return (
    <img
      src={LOGOS[provider] ?? claudeLogo}
      alt={PROVIDER_LABELS[provider] ?? 'Claude'}
      width={size}
      height={size}
      draggable={false}
      className={`shrink-0 object-contain select-none ${provider === 'codex' ? 'dark:invert' : ''} ${className}`}
      style={{ width: size, height: size }}
    />
  );
}
