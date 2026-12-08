import { test, expect, launchYanote, type YanoteApp } from './fixtures.ts';

async function closeLikeTheUser(y: YanoteApp) {
  const closed = y.app.waitForEvent('close');
  await y.window.getByTitle('Cerrar', { exact: true }).click();
  await y.window.getByRole('button', { name: 'Sí, cerrar' }).click();
  await closed;
}

test('dos ventanas (dos proyectos) no mezclan sus pestañas y cada una recupera las suyas', async ({ yanote, dataDir }) => {
  const editorOf = (y: YanoteApp) => y.window.getByRole('textbox', { name: 'markdown editable' });

  await editorOf(yanote).click();
  await yanote.window.keyboard.type('Proyecto A');
  await expect(editorOf(yanote)).toContainText('Proyecto A');

  const second = await launchYanote(dataDir);
  try {
    // The second window starts on its own: none of the first window's tabs
    await expect(editorOf(second)).toBeVisible();
    await expect(editorOf(second)).toHaveText('');
    await editorOf(second).click();
    await second.window.keyboard.type('Proyecto B');
    await expect(editorOf(second)).toContainText('Proyecto B');
    await closeLikeTheUser(second);
  } catch (err) {
    await second.app.close().catch(() => undefined);
    throw err;
  }
  await closeLikeTheUser(yanote);

  const firstAgain = await launchYanote(dataDir);
  const secondAgain = await launchYanote(dataDir);
  try {
    await expect(editorOf(firstAgain)).toContainText('Proyecto A');
    await expect(editorOf(secondAgain)).toContainText('Proyecto B');
  } finally {
    await secondAgain.app.close().catch(() => undefined);
    await firstAgain.app.close().catch(() => undefined);
  }
});
