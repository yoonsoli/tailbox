import '@astryxdesign/core/reset.css';
import '@astryxdesign/core/astryx.css';
import {StrictMode, Suspense, lazy, useCallback, useEffect, useState} from 'react';
import {createRoot} from 'react-dom/client';
import {Theme} from '@astryxdesign/core/theme';
import {InternationalizationProvider} from '@astryxdesign/core/i18n';
import koKR from '@astryxdesign/core/locales/ko-KR.generated.js';
import {Center} from '@astryxdesign/core/Center';
import {Spinner} from '@astryxdesign/core/Spinner';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Button} from '@astryxdesign/core/Button';
import {Icon} from '@astryxdesign/core/Icon';
import {themes, defaultThemeSlug} from './astryx-themes';
import {errorMessage, whoami} from './api/client';
import type {Whoami} from './api/types';
import LoginScreen from './files/LoginScreen';

const ConsoleApp = lazy(() => import('./console/ConsoleApp'));
const FilesApp = lazy(() => import('./files/FilesApp'));

type Boot = {phase: 'loading'} | {phase: 'ready'; who: Whoami} | {phase: 'failed'; message: string};

function FullPageSpinner() {
  return (
    <Center height="100dvh">
      <Spinner size="xl" label="불러오는 중" />
    </Center>
  );
}

function Root() {
  const [boot, setBoot] = useState<Boot>({phase: 'loading'});
  const load = useCallback(() => {
    setBoot({phase: 'loading'});
    whoami()
      .then(who => setBoot({phase: 'ready', who}))
      .catch(e => setBoot({phase: 'failed', message: errorMessage(e)}));
  }, []);
  useEffect(load, [load]);

  if (boot.phase === 'loading') return <FullPageSpinner />;
  if (boot.phase === 'failed')
    return (
      <Center height="100dvh" padding={6}>
        <EmptyState
          icon={<Icon icon="error" size="lg" color="error" />}
          title="TailBox에 연결하지 못했어요"
          description={boot.message}
          actions={<Button label="다시 시도" variant="primary" onClick={load} />}
        />
      </Center>
    );
  const {who} = boot;
  return (
    <Suspense fallback={<FullPageSpinner />}>
      {who.mode === 'console' ? (
        <ConsoleApp />
      ) : who.mode === 'login' ? (
        <LoginScreen name={who.name} onLoggedIn={load} />
      ) : (
        <FilesApp name={who.name} user={who.user} readOnly={who.readOnly} canLogout={who.canLogout} onSignedOut={load} />
      )}
    </Suspense>
  );
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <InternationalizationProvider locale="ko-KR" messages={{'ko-KR': koKR}}>
      <Theme theme={themes[defaultThemeSlug]}>
        <Root />
      </Theme>
    </InternationalizationProvider>
  </StrictMode>,
);
