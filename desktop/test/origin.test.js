import { describe, expect, it } from 'bun:test';
import { serverOrigin } from '../src/origin.js';

describe('serverOrigin', () => {
  it('assumes HTTPS for a bare host and keeps only the origin', () => {
    expect(serverOrigin(' shiori.example.com ')).toBe('https://shiori.example.com');
    expect(serverOrigin('https://shiori.example.com/workplace?x=1')).toBe('https://shiori.example.com');
    expect(serverOrigin('http://192.168.1.20:8080/')).toBe('http://192.168.1.20:8080');
  });

  it('rejects empty, non-web and credential-bearing addresses', () => {
    expect(() => serverOrigin('  ')).toThrow('Enter the address');
    expect(() => serverOrigin('file:///etc/passwd')).toThrow('https://');
    expect(() => serverOrigin('javascript://x')).toThrow('https://');
    expect(() => serverOrigin('https://user:pass@shiori.example.com')).toThrow('user name');
  });
});
