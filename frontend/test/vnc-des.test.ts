import { desEncrypt, vncAuthResponse } from '../src/vnc/des';

const hex = (s: string) => Uint8Array.from(s.match(/../g)!.map((h) => parseInt(h, 16)));
const toHex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');

describe('DES for VNC passwords', () => {
  it('matches the standard test vector', () => {
    expect(toHex(desEncrypt(hex('133457799BBCDFF1'), hex('0123456789ABCDEF')))).toBe('85e813540f0ab405');
  });

  it('answers a challenge as a VNC server expects', () => {
    expect(toHex(vncAuthResponse('secret12', hex('000102030405060708090a0b0c0d0e0f')))).toBe('adcd997f8e16fee575e973f93c2b62b4');
    expect(toHex(vncAuthResponse('secret12-and-more', hex('000102030405060708090a0b0c0d0e0f')))).toBe('adcd997f8e16fee575e973f93c2b62b4');
  });
});
