import { Component, type ReactNode } from 'react';

// ErrorBoundary keeps a page crash or failed chunk download from blanking the dashboard. Keyed by
// path, so navigating to another page starts afresh.
export class ErrorBoundary extends Component<{ children: ReactNode }, { error?: Error }> {
  state: { error?: Error } = {};

  // React already logs the error; this only swaps in the message.
  static getDerivedStateFromError(error: Error) {
    return { error };
  }

  render() {
    if (!this.state.error) return this.props.children;
    return (
      <main>
        <div className="empty" role="alert">
          <strong>Something went wrong on this page</strong>
          {navigator.onLine ? 'Reloading usually fixes it, or try another page.' : 'This device seems to be offline. Reload once it is back.'}
          <div>
            <button type="button" className="btn" onClick={() => window.location.reload()}>
              Reload
            </button>
          </div>
        </div>
      </main>
    );
  }
}
