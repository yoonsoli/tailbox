import {useState} from 'react';
import {AppShell} from '@astryxdesign/core/AppShell';
import {Banner} from '@astryxdesign/core/Banner';
import {Badge} from '@astryxdesign/core/Badge';
import {Item} from '@astryxdesign/core/Item';
import {SideNav, SideNavHeading, SideNavItem, SideNavSection} from '@astryxdesign/core/SideNav';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {VStack} from '@astryxdesign/core/VStack';
import {HardDrive, MonitorSmartphone, Palette, ScrollText} from 'lucide-react';
import {LogoTile} from '../ui/Logo';
import {hrefFor, useHashRoute} from '../lib/useHashRoute';
import {useStatus} from './useStatus';
import {DrivesPage} from './DrivesPage';
import {AddDriveWizard} from './AddDriveWizard';
import {SharePage} from './SharePage';
import {LogPage} from './LogPage';
import {AppearancePage} from './AppearancePage';
import type {Status} from '../api/types';
import {terms} from '../lib/platform';

const PAGES = {
  '': {label: '드라이브', icon: HardDrive},
  share: {label: `이 ${terms.computer} 공유하기`, icon: MonitorSmartphone},
  log: {label: '활동 기록', icon: ScrollText},
  appearance: {label: '모양', icon: Palette},
} as const;

const IN_MAC_APP = navigator.userAgent.includes('TailBoxApp');
const NAV = Object.entries(PAGES).filter(([key]) => IN_MAC_APP || key !== 'appearance');

export default function ConsoleApp() {
  const route = useHashRoute();
  const feed = useStatus();
  const [wizardRun, setWizardRun] = useState(0);
  const {status} = feed;
  const section = route === 'add' ? '' : route;

  return (
    <AppShell
      variant="elevated"
      banner={<SystemBanner status={status} engineError={feed.error} />}
      sideNav={
        <SideNav
          aria-label="TailBox 메뉴"
          header={
            <VStack paddingBlockStart={IN_MAC_APP ? 6 : 0}>
              <SideNavHeading heading="TailBox" icon={<LogoTile size={28} />} headingHref={hrefFor('')} />
            </VStack>
          }
          footer={<TailscaleFooter status={status} />}>
          <SideNavSection title="메뉴" isHeaderHidden>
            {NAV.map(([key, page]) => (
              <SideNavItem
                key={key}
                label={page.label}
                icon={page.icon}
                href={hrefFor(key)}
                isSelected={section === key}
                endContent={
                  key === '' && status && status.drives.length > 0 ? (
                    <Badge label={String(status.drives.length)} />
                  ) : key === 'share' && status?.share.enabled ? (
                    <StatusDot variant="success" label="공유 중" />
                  ) : undefined
                }
              />
            ))}
          </SideNavSection>
        </SideNav>
      }>
      {route === 'add' ? (
        <AddDriveWizard key={wizardRun} onCreated={feed.refresh} onRestart={() => setWizardRun(n => n + 1)} />
      ) : route === 'share' ? (
        <SharePage status={status} refresh={feed.refresh} />
      ) : route === 'log' ? (
        <LogPage drives={status?.drives ?? []} />
      ) : route === 'appearance' ? (
        <AppearancePage />
      ) : (
        <DrivesPage status={status} refresh={feed.refresh} />
      )}
    </AppShell>
  );
}

function SystemBanner({status, engineError}: {status: Status | null; engineError: string | null}) {
  if (engineError)
    return (
      <Banner
        status="error"
        container="section"
        title="TailBox 엔진과 연결이 끊겼어요"
        description="앱을 다시 열어 보세요. 다시 연결되면 이 화면이 저절로 돌아와요."
      />
    );
  if (status && !status.tailscale.running)
    return (
      <Banner
        status="warning"
        container="section"
        title="Tailscale이 꺼져 있어요"
        description={`${terms.trayArea}의 Tailscale 아이콘을 누르고 ‘Connect’를 켜 주세요. 켜지면 동기화가 저절로 이어져요.`}
      />
    );
  return null;
}

function TailscaleFooter({status}: {status: Status | null}) {
  if (!status) return null;
  const ts = status.tailscale;
  return (
    <Item
      density="compact"
      startContent={<StatusDot variant={ts.running ? 'success' : 'warning'} label={ts.running ? '연결됨' : '꺼짐'} />}
      label={ts.running ? 'Tailscale 연결됨' : 'Tailscale 꺼짐'}
      description={ts.self ? `${ts.self.name} · ${ts.self.ip}` : ts.error ?? '연결을 기다리는 중'}
    />
  );
}
