import { describe, it, expect } from 'vitest';
import { topicFromMessage } from '../../src/lib/chatTitle';

describe('topicFromMessage', () => {
  it('takes the first sentence, without markdown, links or slash commands', () => {
    expect(topicFromMessage('arregla el **login** de la app. Luego revisa los tests')).toBe('Arregla el login de la app');
    expect(topicFromMessage('¿Cómo migro https://x.y este proyecto a Go?')).toBe('Cómo migro este proyecto a Go');
    expect(topicFromMessage('/review revisa `src/App.tsx` por favor')).toBe('Revisa src/App.tsx por favor');
  });
  it('keeps titles short', () => {
    expect(topicFromMessage('uno dos tres cuatro cinco seis siete ocho')).toBe('Uno dos tres cuatro cinco seis…');
    expect(topicFromMessage('supercalifragilisticoespialidoso-extremadamente-largo-sin-espacios')).toHaveLength(42);
  });
  it('gives nothing for empty or code-only messages', () => {
    expect(topicFromMessage('   ')).toBe('');
    expect(topicFromMessage('```js\nx()\n```')).toBe('');
  });
});
