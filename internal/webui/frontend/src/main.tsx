import React from 'react';
import ReactDOM from 'react-dom/client';
import App from './App';
import RpgApp from './rpg/RpgApp';
import RemoteApp from './remote/RemoteApp';
import { ErrorBoundary } from './components/ErrorBoundary';
import './index.css';

// /rpg mounts the SNES-style town instead of the chat UI; /remote mounts the
// phone app served by the remote hub. The server's SPA fallback serves
// index.html for any path, so no route is needed there.
const path = window.location.pathname;
const Root = path.startsWith('/rpg') ? RpgApp : path.startsWith('/remote') ? RemoteApp : App;

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ErrorBoundary>
      <Root />
    </ErrorBoundary>
  </React.StrictMode>,
);
