// The connect page remembers one server and opens it. Opening the app again
// goes straight there; Server › Change Server… comes back here with ?change.
import { serverOrigin } from './origin.js';

const STORAGE_KEY = 'shiori.server';

async function reachable(origin) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 8000);
  try {
    // An opaque response is enough: it proves something answered there.
    await fetch(`${origin}/livez`, { mode: 'no-cors', cache: 'no-store', signal: controller.signal });
    return true;
  } catch {
    return false;
  } finally {
    clearTimeout(timer);
  }
}

const params = new URLSearchParams(location.search);
const saved = localStorage.getItem(STORAGE_KEY);
if (saved && !params.has('change')) {
  location.replace(saved);
} else {
  addEventListener('DOMContentLoaded', () => {
    const form = document.getElementById('connect');
    const input = document.getElementById('server');
    const message = document.getElementById('message');
    const button = form.querySelector('button');
    if (saved) input.value = saved;
    input.focus();

    form.addEventListener('submit', async event => {
      event.preventDefault();
      message.hidden = true;
      let origin;
      try {
        origin = serverOrigin(input.value);
      } catch (error) {
        message.textContent = error instanceof TypeError ? 'That address does not look right.' : error.message;
        message.hidden = false;
        return;
      }
      button.disabled = true;
      button.textContent = 'Connecting…';
      if (!(await reachable(origin))) {
        message.textContent = `Nothing answered at ${origin}. Check the address and your network, or ask your administrator.`;
        message.hidden = false;
        button.disabled = false;
        button.textContent = 'Connect';
        return;
      }
      localStorage.setItem(STORAGE_KEY, origin);
      location.replace(origin);
    });
  });
}
