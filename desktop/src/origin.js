// Kept apart from connect.js so it can be tested without a browser.
/** Accepts "shiori.example.com" or a full URL and returns its origin. */
export function serverOrigin(input) {
  const text = input.trim();
  if (!text) throw new Error('Enter the address of your Shiori server.');
  const url = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(text) ? text : `https://${text}`);
  if (url.protocol !== 'https:' && url.protocol !== 'http:') throw new Error('Use an address that starts with https:// or http://.');
  if (url.username || url.password) throw new Error('Leave the user name and password out of the address.');
  return url.origin;
}
