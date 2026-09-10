import React from 'react';
import ReactDOM from 'react-dom/client';
import App from './App';
import RpgApp from './rpg/RpgApp';
import { ErrorBoundary } from './components/ErrorBoundary';
import './index.css';

// /rpg mounts the SNES-style town instead of the chat UI. The server's SPA
// fallback serves index.html for any path, so no route is needed there.
const Root = window.location.pathname.startsWith('/rpg') ? RpgApp : App;

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ErrorBoundary>
      <Root />
    </ErrorBoundary>
  </React.StrictMode>,
);
