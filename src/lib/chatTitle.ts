import { logError } from './logger';

const MAX_WORDS = 6;
const MAX_CHARS = 42;

/**
 * Short tab title for a chat, from the first message: the first sentence without markdown,
 * links or slash commands, at most 6 words / 42 characters. '' when nothing usable is left.
 */
export function topicFromMessage(text: string): string {
  try {
    const clean = String(text || '')
      .replace(/```[\s\S]*?```/g, ' ')
      .replace(/`([^`]*)`/g, '$1')
      .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
      .replace(/https?:\/\/\S+/g, ' ')
      .replace(/^\s*\/\S+/, ' ')
      .replace(/[#>*_~|]+/g, ' ')
      .replace(/\s+/g, ' ')
      .trim();
    const sentence = clean.split(/(?<=[.!?¿¡:;])\s|\n/)[0].replace(/[.!?:;,¿¡]+$/g, '').replace(/^[¿¡]+/, '').trim();
    if (!sentence) return '';
    let title = sentence.split(' ').slice(0, MAX_WORDS).join(' ');
    if (title.length > MAX_CHARS) title = `${title.slice(0, MAX_CHARS - 1).trimEnd()}…`;
    else if (title.length < sentence.length) title = `${title}…`;
    return title.charAt(0).toUpperCase() + title.slice(1);
  } catch (err) {
    logError('chatTitle.topicFromMessage', err);
    return '';
  }
}

/** Claude's own short session title ("generate_session_title"), when the backend offers it. */
export async function claudeTitle(tabId: string, description: string): Promise<string> {
  try {
    const title = await window.yanoteAPI?.claudeTitle?.(tabId, description.slice(0, 2000));
    return typeof title === 'string' ? title.trim().replace(/^["'«]+|["'»]+$/g, '').slice(0, 60) : '';
  } catch (err) {
    logError('chatTitle.claudeTitle', err, { tabId });
    return '';
  }
}
