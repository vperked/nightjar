import { useEffect, useRef, useState, type FormEvent } from 'react';
import type { RemoteHost } from '../api/types';
import { RfbClient, type RfbState } from '../vnc/rfb';
import { Section } from './ui';

const DEFAULT_PORT = 5900;

const portKey = (id: string) => `nightjar.vnc-port.${id}`;

function savedPort(id: string, found: number[]): number {
  const kept = Number(localStorage.getItem(portKey(id)));
  if (kept >= 1 && kept <= 65535) return kept;
  return found[0] ?? DEFAULT_PORT;
}

function socketURL(id: string, port: number): string {
  const scheme = location.protocol === 'https:' ? 'wss' : 'ws';
  return `${scheme}://${location.host}/api/hosts/${encodeURIComponent(id)}/vnc?port=${port}`;
}

/** Returns why the desktop can't be opened, or an empty string. */
function whyNot(h: RemoteHost): string {
  if (h.address.startsWith('http://')) return 'Its agent serves plain HTTP. Reinstall it with HTTPS to use its remote desktop from here.';
  if (!h.readings) return h.status === 'offline' ? 'The agent is offline.' : '';
  if (!h.readings.vnc) return 'Its agent is from before remote desktop. It updates itself to this dashboard’s build shortly.';
  return '';
}

/**
 * Remote desktop for a server, relayed by its agent to a VNC server on that machine's loopback,
 * so the VNC server needs no open port.
 */
export function RemoteDesktop({ h }: { h: RemoteHost }) {
  const found = h.readings?.vnc_ports ?? [];
  const [port, setPort] = useState(() => String(savedPort(h.id, found)));
  const [open, setOpen] = useState(false);
  const blocked = whyNot(h);

  const aside = <span className="small ink-3">{found.length ? `VNC on ${found.map((p) => `:${p}`).join(', ')}` : h.readings?.vnc ? 'no VNC server seen' : 'through the agent'}</span>;

  if (open) {
    return <Viewer h={h} port={Number(port)} onClose={() => setOpen(false)} />;
  }

  const start = (e: FormEvent) => {
    e.preventDefault();
    const p = Number(port);
    if (!(p >= 1 && p <= 65535)) return;
    localStorage.setItem(portKey(h.id), String(p));
    setOpen(true);
  };

  return (
    <Section label="Remote desktop" aside={aside}>
      {blocked ? (
        <p className="form-help">{blocked}</p>
      ) : (
        <form className="vnc-start" onSubmit={start}>
          <label className="vnc-port">
            <span className="small ink-3">VNC port</span>
            <input className="field mono" inputMode="numeric" value={port} onChange={(e) => setPort(e.target.value.replace(/\D/g, '').slice(0, 5))} aria-label="VNC port" />
          </label>
          {found.length > 1 && (
            <div className="vnc-found" role="group" aria-label="VNC servers found">
              {found.map((p) => (
                <button key={p} type="button" className={`btn-quiet${String(p) === port ? ' on' : ''}`} onClick={() => setPort(String(p))}>
                  :{p}
                </button>
              ))}
            </div>
          )}
          <button className="btn" type="submit" disabled={!port}>
            Open desktop
          </button>
          <p className="form-help vnc-help">
            Connects to a VNC server on {h.name} itself (x11vnc, TigerVNC, wayvnc, or a virtual machine’s console), through the agent’s HTTPS. It can listen on 127.0.0.1 only.
          </p>
        </form>
      )}
    </Section>
  );
}

const STATE_WORD: Record<RfbState, string> = { connecting: 'Connecting…', password: 'Password needed', connected: 'Connected', closed: 'Closed' };

function Viewer({ h, port, onClose }: { h: RemoteHost; port: number; onClose: () => void }) {
  const wrap = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const client = useRef<RfbClient | null>(null);
  const [state, setState] = useState<RfbState>('connecting');
  const [why, setWhy] = useState('');
  const [name, setName] = useState('');
  const [size, setSize] = useState<[number, number]>([0, 0]);
  const [fit, setFit] = useState(true);
  const [password, setPassword] = useState('');
  const [remoteClip, setRemoteClip] = useState('');
  const [text, setText] = useState('');
  const [clipOpen, setClipOpen] = useState(false);
  const [bell, setBell] = useState(false);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (!canvas.current) return;
    setState('connecting');
    setWhy('');
    let c: RfbClient;
    try {
      c = new RfbClient(socketURL(h.id, port), canvas.current, {
        state: (s, detail) => {
          setState(s);
          if (detail) setWhy(detail);
          if (s === 'connected') canvas.current?.focus();
        },
        name: setName,
        resize: (w, hh) => setSize([w, hh]),
        clipboard: setRemoteClip,
        bell: () => {
          setBell(true);
          setTimeout(() => setBell(false), 300);
        },
      });
    } catch (e) {
      setState('closed');
      setWhy(e instanceof Error ? e.message : String(e));
      return;
    }
    client.current = c;
    return () => {
      c.disconnect();
      client.current = null;
    };
  }, [h.id, port, attempt]);

  const login = (e: FormEvent) => {
    e.preventDefault();
    client.current?.sendPassword(password);
    setPassword('');
  };

  const fullscreen = () => {
    if (document.fullscreenElement) document.exitFullscreen();
    else wrap.current?.requestFullscreen?.();
    canvas.current?.focus();
  };

  const live = state === 'connected';
  return (
    <section className={`vnc${bell ? ' bell' : ''}`} ref={wrap} aria-label={`Remote desktop of ${h.name}`}>
      <div className="vnc-bar">
        <span className={`vnc-state ${state}`}>
          <span className="vnc-dot" aria-hidden="true" />
          {STATE_WORD[state]}
        </span>
        <span className="vnc-title truncate" title={name}>
          {name || `${h.name} :${port}`}
          {size[0] > 0 && (
            <span className="ink-3 num">
              {' '}
              · {size[0]}×{size[1]}
            </span>
          )}
        </span>
        <div className="vnc-tools">
          <button className="btn-quiet" type="button" disabled={!live} onClick={() => (client.current?.ctrlAltDel(), canvas.current?.focus())} title="Send Ctrl+Alt+Del">
            Ctrl+Alt+Del
          </button>
          <button className={`btn-quiet${clipOpen ? ' on' : ''}`} type="button" disabled={!live} onClick={() => setClipOpen((o) => !o)} aria-expanded={clipOpen}>
            Clipboard
          </button>
          <button
            className={`btn-quiet${fit ? ' on' : ''}`}
            type="button"
            onClick={() => setFit((f) => !f)}
            title={fit ? 'Showing it to fit; show it at full size' : 'Showing it at full size; fit it to the window'}
          >
            {fit ? 'Fit' : '1:1'}
          </button>
          <button className="btn-quiet" type="button" onClick={fullscreen}>
            Full screen
          </button>
          {state === 'closed' ? (
            <>
              <button className="btn" type="button" onClick={() => setAttempt((n) => n + 1)}>
                Reconnect
              </button>
              <button className="btn-quiet" type="button" onClick={onClose}>
                Close
              </button>
            </>
          ) : (
            <button className="btn-quiet danger" type="button" onClick={onClose}>
              Disconnect
            </button>
          )}
        </div>
      </div>

      {clipOpen && live && (
        <div className="vnc-clip">
          <label>
            <span className="small ink-3">On {h.name}’s clipboard</span>
            <textarea className="field mono" readOnly value={remoteClip} placeholder="Copy something there and it shows here." rows={3} />
          </label>
          <label>
            <span className="small ink-3">Text to send</span>
            <textarea className="field mono" value={text} onChange={(e) => setText(e.target.value)} rows={3} />
          </label>
          <div className="vnc-clip-actions">
            <button className="btn-quiet" type="button" disabled={!text} onClick={() => client.current?.sendClipboard(text)} title="Put it on the remote clipboard, to paste there">
              Put on its clipboard
            </button>
            <button
              className="btn-quiet"
              type="button"
              disabled={!text}
              onClick={() => (client.current?.typeText(text), canvas.current?.focus())}
              title="Type it key by key, for where pasting does not work (a login prompt)"
            >
              Type it
            </button>
          </div>
        </div>
      )}

      <div className={`vnc-screen${fit ? ' fit' : ''}`}>
        <canvas ref={canvas} tabIndex={0} className={live ? '' : 'idle'} aria-label="Remote screen: click to type into it" />
        {state === 'password' && (
          <form className="vnc-over" onSubmit={login}>
            <span className="vnc-over-head">The VNC server asks for its password</span>
            <input className="field" type="password" autoFocus autoComplete="off" value={password} onChange={(e) => setPassword(e.target.value)} aria-label="VNC password" />
            <button className="btn" type="submit">
              Log in
            </button>
          </form>
        )}
        {state === 'connecting' && (
          <div className="vnc-over quiet">
            Connecting to :{port} on {h.name}…
          </div>
        )}
        {state === 'closed' && (
          <div className="vnc-over" role="alert">
            <span className="vnc-over-head">{why ? 'The remote desktop closed' : 'Disconnected'}</span>
            {why && <p className="vnc-why">{why}</p>}
          </div>
        )}
      </div>
    </section>
  );
}
