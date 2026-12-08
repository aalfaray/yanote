import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react';
import { ClaudeChatView } from '../../src/components/ClaudeChatView';
import { TabBar } from '../../src/components/TabBar';
import { toSavedTabs, restoreTab } from '../../src/lib/session';

describe('Codex chat integration', () => {
  let api: any;
  let emit: (event: any) => void;
  beforeEach(() => {
    api = {
      codexStart: vi.fn().mockResolvedValue({ success: true }),
      codexStop: vi.fn(),
      codexSend: vi.fn().mockResolvedValue({ success: true }),
      codexInterrupt: vi.fn().mockResolvedValue({ success: true }),
      codexSetPermissionMode: vi.fn().mockResolvedValue({ success: true }),
      onCodexEvent: vi.fn((cb: any) => { emit = cb; return () => {}; }),
      claudeStart: vi.fn(), agyStart: vi.fn(),
    };
    window.yanoteAPI = api;
  });

  it('opens Codex from the new-tab menu and preserves the provider across restarts', () => {
    const onNewClaude = vi.fn();
    render(<TabBar tabs={[]} activeTabId="" onSelectTab={vi.fn()} onCloseTab={vi.fn()} onNewTab={vi.fn()} onNewClaude={onNewClaude} />);
    fireEvent.click(screen.getByTitle(/Elegir tipo de pestaña nueva/));
    fireEvent.click(screen.getByRole('menuitem', { name: /Chat con Codex/ }));
    expect(onNewClaude).toHaveBeenCalledWith('codex');
    const [saved] = toSavedTabs([{ id: 'c', title: 'Codex', kind: 'claude', provider: 'codex', path: null, content: '', sessionId: 'saved-id' }]);
    expect(restoreTab(saved, 'restored')).toMatchObject({ provider: 'codex', sessionId: 'saved-id' });
  });

  it('sends through Codex only, changes its sandbox and stops an active turn', async () => {
    render(<ClaudeChatView tabId="c" provider="codex" isActive />);
    await waitFor(() => expect(screen.getByLabelText('Enviar')).toBeDisabled());
    expect(api.codexStart).toHaveBeenCalledWith(expect.objectContaining({ id: 'c', permissionMode: 'danger-full-access' }));
    act(() => emit({ id: 'c', type: 'capabilities', commands: [], models: [], modes: [{ id: 'read-only', name: 'Solo lectura' }, { id: 'workspace-write', name: 'Editar carpeta' }] }));
    fireEvent.change(screen.getByLabelText('Modo de permisos'), { target: { value: 'workspace-write' } });
    expect(api.codexSetPermissionMode).toHaveBeenCalledWith('c', 'workspace-write');
    fireEvent.change(screen.getByLabelText('Mensaje para Codex'), { target: { value: 'Implementa' } });
    await waitFor(() => expect(screen.getByLabelText('Enviar')).toBeEnabled());
    fireEvent.click(screen.getByLabelText('Enviar'));
    expect(api.codexSend).toHaveBeenCalledWith('c', { text: 'Implementa', images: [] });
    fireEvent.click(screen.getByLabelText('Detener'));
    expect(api.codexInterrupt).toHaveBeenCalledWith('c');
    expect(api.claudeStart).not.toHaveBeenCalled();
    expect(api.agyStart).not.toHaveBeenCalled();
    expect(screen.queryByLabelText(/Cuenta de Claude/)).not.toBeInTheDocument();
  });

  it('loads the saved Codex transcript and signs in the chat Codex account, never the Claude one', async () => {
    api.codexHistory = vi.fn().mockResolvedValue([{ type: 'assistant', message: { id: 'old', content: [{ type: 'text', text: 'Respuesta anterior' }] } }]);
    api.claudeAccounts = { list: vi.fn(), setActive: vi.fn(), copySession: vi.fn() };
    const onLogin = vi.fn();
    render(<ClaudeChatView tabId="c" provider="codex" resumeSessionId="saved-id" accountId="acc-2" isActive onLogin={onLogin} />);
    expect(await screen.findByText('Respuesta anterior')).toBeInTheDocument();
    // The transcript is read from that account's CODEX_HOME
    expect(api.codexHistory).toHaveBeenCalledWith('saved-id', 'acc-2');
    fireEvent.click(screen.getByLabelText('Iniciar sesión en Codex'));
    expect(onLogin).toHaveBeenCalledWith(expect.objectContaining({ id: 'acc-2' }));
    expect(api.claudeAccounts.list).not.toHaveBeenCalled();
    act(() => emit({ id: 'c', type: 'message', message: { type: 'assistant', error: 'authentication_failed', message: { content: [] } } }));
    expect(screen.getByRole('alert')).toHaveTextContent('Iniciar sesión en Codex');
    expect(screen.getByRole('alert')).not.toHaveTextContent('Anthropic');
  });

  it('shows the working folder the backend started in and opens it in Explorer when clicked', async () => {
    api.codexStart = vi.fn().mockResolvedValue({ success: true, cwd: String.raw`C:\proyectos\pentesting` });
    api.openPath = vi.fn().mockResolvedValue('');
    render(<ClaudeChatView tabId="p" provider="codex" isActive />);
    const path = await screen.findByRole('button', { name: String.raw`Abrir C:\proyectos\pentesting en el Explorador` });
    fireEvent.click(path);
    expect(api.openPath).toHaveBeenCalledWith(String.raw`C:\proyectos\pentesting`);
  });

  it('switches a Codex chat to another Codex account, carrying the conversation over', async () => {
    const accounts = [
      { id: 'default', name: 'Principal', configDir: null, isDefault: true },
      { id: 'acc-2', name: 'Trabajo', configDir: 'C:\data\codex-accounts\acc-2', isDefault: false },
    ];
    api.codexAccounts = {
      list: vi.fn().mockResolvedValue({ accounts, activeId: 'default' }),
      status: vi.fn().mockResolvedValue({ success: true, loggedIn: true, method: 'chatgpt' }),
      copySession: vi.fn().mockResolvedValue({ success: true, copied: true }),
      setActive: vi.fn().mockResolvedValue(true),
      add: vi.fn(), rename: vi.fn(), remove: vi.fn(), logout: vi.fn(), loginCommand: vi.fn(),
    };
    const onAccountChange = vi.fn();
    render(<ClaudeChatView tabId="k" provider="codex" isActive resumeSessionId="0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee" onAccountChange={onAccountChange} />);
    await waitFor(() => expect(api.codexStart).toHaveBeenCalledWith(expect.objectContaining({ id: 'k', accountId: 'default' })));
    fireEvent.click(await screen.findByRole('button', { name: 'Cuenta de Codex: Principal' }));
    expect(await screen.findByRole('dialog', { name: 'Cuentas de Codex' })).toBeInTheDocument();
    fireEvent.click(await screen.findByTitle('Continuar este chat con Trabajo'));
    await waitFor(() => expect(api.codexAccounts.copySession).toHaveBeenCalledWith('0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee', 'default', 'acc-2'));
    expect(api.codexAccounts.setActive).toHaveBeenCalledWith('acc-2');
    expect(onAccountChange).toHaveBeenCalledWith('acc-2');
    await waitFor(() => expect(api.codexStart).toHaveBeenLastCalledWith(expect.objectContaining({ accountId: 'acc-2' })));
  });
});
