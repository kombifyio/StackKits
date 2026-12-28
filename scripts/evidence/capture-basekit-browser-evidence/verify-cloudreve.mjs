export async function verifyCloudreveDemoFile(page, deadline, demoEnabled = true) {
  let lastError = '';
  while (Date.now() < deadline) {
    const result = await page.evaluate(async ({ folderName, fileName, requireDemoFile }) => {
      function tokenFromSession(session) {
        if (!session || typeof session !== 'object') return '';
        return String(
          session?.token?.access_token ||
          session?.token?.accessToken ||
          session?.access_token ||
          session?.accessToken ||
          '',
        ).trim();
      }

      function stackkitBridgeMarker() {
        try {
          const marker = JSON.parse(window.localStorage.getItem('stackkit_files_session_bridge') || '{}');
          return marker && typeof marker === 'object' ? marker : {};
        } catch {
          return {};
        }
      }

      async function listFiles(token, uri) {
        const query = new URLSearchParams({ uri, page_size: '200' });
        const response = await fetch(`/api/v4/file?${query.toString()}`, {
          headers: { authorization: `Bearer ${token}` },
        });
        if (!response.ok) {
          throw new Error(`Cloudreve file list ${uri} returned HTTP ${response.status}`);
        }
        const body = await response.json();
        if (body.code && body.code !== 0) {
          throw new Error(`Cloudreve file list ${uri} returned code ${body.code}: ${body.msg || ''}`);
        }
        return body?.data?.files || body?.files || [];
      }

      let state;
      try {
        state = JSON.parse(window.localStorage.getItem('cloudreve_session') || '{}');
      } catch (error) {
        return { ok: false, reason: `Cloudreve browser session is not valid JSON: ${error.message}` };
      }
      const sessions = state && typeof state.sessions === 'object' && state.sessions ? state.sessions : {};
      const current = String(state.current || '').trim();
      const candidates = [];
      if (current && sessions[current]) {
        candidates.push([current, sessions[current]]);
      }
      for (const entry of Object.entries(sessions)) {
        if (!candidates.some(([id]) => id === entry[0])) {
          candidates.push(entry);
        }
      }
      if (candidates.length === 0) {
        return { ok: false, reason: 'Cloudreve browser session is missing from localStorage' };
      }
      const bridge = stackkitBridgeMarker();
      if (bridge.verification !== 'stackkit-cloudreve-session-bridge') {
        return { ok: false, reason: 'Cloudreve browser session did not come from the StackKit Files session bridge' };
      }
      const bridgeCurrent = String(bridge.current || '').trim();
      if (!bridgeCurrent) {
        return { ok: false, reason: 'StackKit Files session bridge marker does not name the Cloudreve user' };
      }
      if (current !== bridgeCurrent) {
        return { ok: false, reason: `Cloudreve current user ${current || '<missing>'} does not match StackKit bridge user ${bridgeCurrent}` };
      }
      if (!sessions[bridgeCurrent]) {
        return { ok: false, reason: `Cloudreve session ${bridgeCurrent} named by the StackKit bridge marker is missing` };
      }

      let lastFailure = '';
      for (const [userId, session] of [[bridgeCurrent, sessions[bridgeCurrent]]]) {
        const token = tokenFromSession(session);
        if (!token) {
          lastFailure = `Cloudreve session ${userId || '<unknown>'} has no access token`;
          continue;
        }
        try {
          const rootFiles = await listFiles(token, 'cloudreve://my');
          if (!requireDemoFile) {
            // Demo data is disabled: the authenticated root listing already
            // proves the bridge-created Cloudreve session against the API.
            return {
              ok: true,
              currentUser: userId || current || '<unknown>',
              verification: 'cloudreve-browser-session-api',
              bridgeVerification: bridge.verification,
              bridgeCurrentUser: String(bridge.current || ''),
            };
          }
          const folder = rootFiles.find((file) => Number(file.type) === 1 && file.name === folderName);
          if (!folder) {
            lastFailure = `Cloudreve session ${userId || '<unknown>'} did not list ${folderName}`;
            continue;
          }
          for (const folderURI of [`cloudreve://my/${encodeURIComponent(folderName)}`, `cloudreve://my/${folderName}`]) {
            const childFiles = await listFiles(token, folderURI);
            const readme = childFiles.find((file) => Number(file.type) === 0 && file.name === fileName);
            if (readme) {
              return {
                ok: true,
                currentUser: userId || current || '<unknown>',
                verification: 'cloudreve-browser-session-api',
                bridgeVerification: bridge.verification,
                bridgeCurrentUser: String(bridge.current || ''),
              };
            }
            lastFailure = `Cloudreve folder ${folderURI} did not list ${fileName}`;
          }
        } catch (error) {
          lastFailure = error.message;
        }
      }
      return { ok: false, reason: lastFailure || 'Cloudreve demo file was not found from the browser session' };
    }, { folderName: 'StackKit Demo', fileName: 'README.txt', requireDemoFile: demoEnabled });
    if (result.ok) {
      if (!demoEnabled) {
        return {
          demoData: 'disabled',
          demoContent: 'cloudreve-owner-session',
          verification: result.verification,
          identityBridge: 'stackkit-cloudreve-local-session',
          bridgeVerification: result.bridgeVerification,
          bridgeCurrentUser: result.bridgeCurrentUser,
          cloudreveSessionUser: String(result.currentUser || ''),
        };
      }
      return {
        demoData: 'enabled',
        demoContent: 'cloudreve-demo-file',
        seededFolder: 'StackKit Demo',
        seededFile: 'README.txt',
        verification: result.verification,
        identityBridge: 'stackkit-cloudreve-local-session',
        bridgeVerification: result.bridgeVerification,
        bridgeCurrentUser: result.bridgeCurrentUser,
        cloudreveSessionUser: String(result.currentUser || ''),
      };
    }
    lastError = result.reason || (demoEnabled
      ? 'Cloudreve demo file was not provable from the browser session'
      : 'Cloudreve bridge session was not provable from the browser session');
    await page.waitForTimeout(500);
  }
  throw new Error(lastError || 'Cloudreve browser session evidence was not provable');
}
