import {useCallback, useEffect, useMemo, useState, type CSSProperties} from 'react';
import {Banner} from '@astryxdesign/core/Banner';
import {BreadcrumbItem, Breadcrumbs} from '@astryxdesign/core/Breadcrumbs';
import {Button} from '@astryxdesign/core/Button';
import {Card} from '@astryxdesign/core/Card';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {FormLayout} from '@astryxdesign/core/FormLayout';
import {Grid} from '@astryxdesign/core/Grid';
import {Icon} from '@astryxdesign/core/Icon';
import {IconButton} from '@astryxdesign/core/IconButton';
import {Layout, LayoutContent, LayoutFooter, LayoutHeader} from '@astryxdesign/core/Layout';
import {List, ListItem} from '@astryxdesign/core/List';
import {ScrollableArea} from '@astryxdesign/core/ScrollableArea';
import {SelectableCard} from '@astryxdesign/core/SelectableCard';
import {Skeleton} from '@astryxdesign/core/Skeleton';
import {Spinner} from '@astryxdesign/core/Spinner';
import {HStack, StackItem, VStack} from '@astryxdesign/core/Stack';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {Step, Stepper} from '@astryxdesign/core/Stepper';
import {Heading, Text} from '@astryxdesign/core/Text';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Code} from '@astryxdesign/core/Code';
import {Center} from '@astryxdesign/core/Center';
import {
  ChevronRight,
  CircleCheckBig,
  CornerLeftUp,
  Folder,
  FolderOpen,
  KeyRound,
  Laptop,
  Lightbulb,
  PencilLine,
  RefreshCw,
  Server,
  X,
} from 'lucide-react';
import {engine, errorMessage} from '../api/client';
import type {
  DiscoverResponse,
  Drive,
  ListEntry,
  RemoteSize,
  RemoteSpec,
  TestResult,
  TestStepId,
} from '../api/types';
import {
  LINK_BYTES_PER_SEC,
  defaultLocal,
  formatBytes,
  formatCount,
  formatDuration,
  parentPath,
  peerNameFromURL,
  sshAddress,
} from '../lib/format';
import {navigate} from '../lib/useHashRoute';
import {terms} from '../lib/platform';


const STEPS = ['연결할 곳', '연결 확인', '폴더 선택', '완료'] as const;

type Target =
  | {kind: 'ssh'; title: string; host: string; port?: number; user?: string; identityFile?: string}
  | {kind: 'tailscale'; title: string; url: string};

type Choice = {kind: 'ssh' | 'tailscale'; key: string | null};

type Manual = {host: string; port: string; user: string; identityFile: string};

const remoteFor = (t: Target, path: string): RemoteSpec =>
  t.kind === 'ssh'
    ? {kind: 'ssh', host: t.host, port: t.port, user: t.user, identityFile: t.identityFile, path}
    : {kind: 'tailscale', url: t.url, path};

const CHECK_STEPS: Record<Target['kind'], TestStepId[]> = {
  ssh: ['tailscale', 'reach', 'ssh', 'helper', 'ping'],
  tailscale: ['tailscale', 'reach', 'ping'],
};
const CHECK_LABELS: Record<TestStepId, string> = {
  tailscale: 'Tailscale',
  reach: '서버 도달',
  ssh: 'SSH 로그인',
  helper: '도우미 실행',
  ping: '응답',
};

type Check =
  | {phase: 'running'}
  | {phase: 'failed'; message: string}
  | {phase: 'done'; result: TestResult; shown: number};

const MANUAL_KEY = 'manual';
const LARGE_FIRST_SYNC_SEC = 30 * 60;


const footerZone: CSSProperties = {flexBasis: 0};

export function AddDriveWizard({onCreated, onRestart}: {onCreated: () => void; onRestart: () => void}) {
  const [step, setStep] = useState(0);

  const [discover, setDiscover] = useState<DiscoverResponse | null>(null);
  const [discoverError, setDiscoverError] = useState<string | null>(null);
  const [choice, setChoice] = useState<Choice>({kind: 'ssh', key: null});
  const [manual, setManual] = useState<Manual>({host: '', port: '22', user: '', identityFile: ''});
  const [attempted, setAttempted] = useState(false);
  const [installedTarget, setInstalledTarget] = useState<Target | null>(null);

  const [check, setCheck] = useState<Check>({phase: 'running'});

  const [path, setPath] = useState('');
  const [name, setName] = useState('');
  const [customLocal, setCustomLocal] = useState<string | null>(null);
  const [created, setCreated] = useState<Drive | null>(null);
  const [createError, setCreateError] = useState<string | null>(null);

  const loadDiscover = useCallback(() => {
    setDiscover(null);
    setDiscoverError(null);
    engine
      .discover()
      .then(d => {
        setDiscover(d);
        setChoice(c => {
          if (c.key) return c;
          const ssh = d.sshHosts.find(h => h.peer?.online) ?? d.sshHosts[0];
          return {kind: 'ssh', key: ssh ? ssh.alias : MANUAL_KEY};
        });
      })
      .catch(e => setDiscoverError(errorMessage(e)));
  }, []);
  useEffect(loadDiscover, [loadDiscover]);

  const chosenTarget = useMemo((): Target | null => {
    if (!choice.key) return null;
    if (choice.kind === 'ssh') {
      if (choice.key === MANUAL_KEY) {
        const host = manual.host.trim();
        if (!host) return null;
        const port = Number(manual.port) || undefined;
        return {
          kind: 'ssh',
          title: host,
          host,
          port: port === 22 ? undefined : port,
          user: manual.user.trim() || undefined,
          identityFile: manual.identityFile.trim() || undefined,
        };
      }
      const h = discover?.sshHosts.find(x => x.alias === choice.key);
      return h ? {kind: 'ssh', title: h.alias, host: h.alias} : null;
    }
    const p = discover?.peers.find(x => x.name === choice.key);
    return p ? {kind: 'tailscale', title: p.name, url: `https://${p.dnsName}:10443`} : null;
  }, [choice, manual, discover]);

  const target = installedTarget ?? chosenTarget;

  const runCheck = useCallback((t: Target) => {
    setCheck({phase: 'running'});
    engine
      .test(remoteFor(t, ''))
      .then(result => {
        setCheck({phase: 'done', result, shown: 0});
        setPath(p => p || result.suggestedPath || result.home || '/');
      })
      .catch(e => setCheck({phase: 'failed', message: errorMessage(e)}));
  }, []);

  useEffect(() => {
    if (check.phase !== 'done' || check.shown >= check.result.steps.length) return;
    const id = window.setTimeout(() => setCheck(c => (c.phase === 'done' ? {...c, shown: c.shown + 1} : c)), 220);
    return () => window.clearTimeout(id);
  }, [check]);

  const checkSettled = check.phase === 'done' && check.shown >= check.result.steps.length;
  const checkOK = checkSettled && check.phase === 'done' && check.result.ok;

  const goNext = async () => {
    if (step === 0) {
      setAttempted(true);
      if (!chosenTarget) return;
      setInstalledTarget(null);
      setPath('');
      setName(n => n || chosenTarget.title);
      runCheck(chosenTarget);
      setStep(1);
    } else if (step === 1) {
      if (checkOK) setStep(2);
    } else if (step === 2 && target) {
      setCreateError(null);
      try {
        const drive = await engine.createDrive({
          name: name.trim() || target.title,
          remote: remoteFor(target, path),
          local: customLocal ?? undefined,
        });
        setCreated(drive);
        onCreated();
        setStep(3);
      } catch (e) {
        setCreateError(errorMessage(e));
      }
    }
  };

  const nextLabel = ['다음', '다음', '동기화 시작', ''][step];
  const nextDisabled = step === 1 && !checkOK;

  return (
    <Layout
      height="fill"
      contentWidth={720}
      padding={5}
      defaultHasDividers
      header={
        <LayoutHeader hasDivider={false}>
          <VStack gap={5}>
            <HStack gap={3} vAlign="center">
              <StackItem size="fill">
                <Heading level={1}>드라이브 추가</Heading>
              </StackItem>
              {step < 3 && <Button label="취소" variant="ghost" onClick={() => navigate('')} />}
            </HStack>
            <Stepper
              activeStep={step}
              orientation="horizontal"
              onStepClick={i => i < step && step < 3 && setStep(i)}
              label="드라이브 추가 진행 단계"
              density="balanced"
              indicatorPosition="on-track">
              {STEPS.map((label, i) => (
                <Step
                  key={label}
                  step={i}
                  label={label}
                  status={i === 1 && step === 1 && check.phase !== 'running' && checkSettled && !checkOK ? 'error' : undefined}
                />
              ))}
            </Stepper>
          </VStack>
        </LayoutHeader>
      }
      content={
        <LayoutContent>
          {step === 0 && (
            <ChooseStep
              discover={discover}
              discoverError={discoverError}
              reload={loadDiscover}
              choice={choice}
              setChoice={setChoice}
              manual={manual}
              setManual={setManual}
              showErrors={attempted}
            />
          )}
          {step === 1 && target && (
            <CheckStep
              target={target}
              check={check}
              retry={() => runCheck(target)}
              onKeyInstalled={spec => {
                const next: Target = {
                  kind: 'ssh',
                  title: target.title,
                  host: spec.kind === 'ssh' ? spec.host : target.title,
                  port: spec.kind === 'ssh' ? spec.port : undefined,
                  user: spec.kind === 'ssh' ? spec.user : undefined,
                  identityFile: spec.kind === 'ssh' ? spec.identityFile : undefined,
                };
                setInstalledTarget(next);
                runCheck(next);
              }}
              sshDefaults={sshDefaultsFor(target, discover)}
            />
          )}
          {step === 2 && target && (
            <FolderStep
              target={target}
              path={path}
              setPath={setPath}
              home={check.phase === 'done' ? check.result.home : '/'}
              name={name}
              setName={setName}
              customLocal={customLocal}
              setCustomLocal={setCustomLocal}
              createError={createError}
            />
          )}
          {step === 3 && created && <DoneStep drive={created} />}
        </LayoutContent>
      }
      footer={
        <LayoutFooter>
          <HStack gap={3} vAlign="center">
            <StackItem size="fill" style={footerZone}>
              {step === 3 && <Button label="하나 더 추가" variant="ghost" onClick={onRestart} />}
            </StackItem>
            <Text type="supporting" color="secondary">
              {step + 1} / {STEPS.length}
            </Text>
            <StackItem size="fill" style={footerZone}>
              <HStack gap={3} hAlign="end">
                {step === 3 ? (
                  <Button label="드라이브 목록으로" onClick={() => navigate('')} />
                ) : (
                  <>
                    <Button label="이전" variant="secondary" isDisabled={step === 0} onClick={() => setStep(s => Math.max(0, s - 1))} />
                    <Button label={nextLabel} variant="primary" isDisabled={nextDisabled} clickAction={goNext} />
                  </>
                )}
              </HStack>
            </StackItem>
          </HStack>
        </LayoutFooter>
      }
    />
  );
}

function sshDefaultsFor(t: Target, d: DiscoverResponse | null) {
  if (t.kind !== 'ssh') return null;
  const h = d?.sshHosts.find(x => x.alias === t.host);
  return {host: h?.hostName ?? t.host, port: h?.port ?? t.port, user: h?.user ?? t.user ?? ''};
}

function StepIntro({title, children}: {title: string; children: React.ReactNode}) {
  return (
    <VStack gap={1}>
      <Heading level={2}>{title}</Heading>
      <Text type="supporting" color="secondary">
        {children}
      </Text>
    </VStack>
  );
}


function ChooseStep(props: {
  discover: DiscoverResponse | null;
  discoverError: string | null;
  reload: () => void;
  choice: Choice;
  setChoice: (c: Choice) => void;
  manual: Manual;
  setManual: (m: Manual) => void;
  showErrors: boolean;
}) {
  const {discover, discoverError, reload, choice, setChoice, manual, setManual, showErrors} = props;
  const pickKind = (kind: Choice['kind']) => {
    if (kind === choice.kind) return;
    const first =
      kind === 'ssh'
        ? (discover?.sshHosts[0]?.alias ?? MANUAL_KEY)
        : (discover?.peers.find(p => p.tailbox && p.online)?.name ?? null);
    setChoice({kind, key: first});
  };

  return (
    <VStack gap={5}>
      <StepIntro title="무엇을 연결할까요?">어디에 있는 폴더를 {terms.toThisComputer} 가져올지 골라 주세요.</StepIntro>
      <Grid columns={{minWidth: 240}} gap={3}>
        <SelectableCard label="연구실 서버 (SSH)" isSelected={choice.kind === 'ssh'} onChange={() => pickKind('ssh')} padding={4}>
          <VStack gap={2}>
            <HStack gap={2} vAlign="center">
              <Icon icon={Server} />
              <Text type="label">연구실 서버 (SSH)</Text>
            </HStack>
            <Text type="supporting">평소 SSH로 접속하는 서버예요. 서버에는 아무것도 설치하지 않아요.</Text>
          </VStack>
        </SelectableCard>
        <SelectableCard
          label="내 다른 컴퓨터 (TailBox 공유)"
          isSelected={choice.kind === 'tailscale'}
          onChange={() => pickKind('tailscale')}
          padding={4}>
          <VStack gap={2}>
            <HStack gap={2} vAlign="center">
              <Icon icon={Laptop} />
              <Text type="label">내 다른 컴퓨터 (TailBox 공유)</Text>
            </HStack>
            <Text type="supporting">TailBox 공유를 켠 컴퓨터예요. 비밀번호도 키도 필요 없어요.</Text>
          </VStack>
        </SelectableCard>
      </Grid>

      {discover && !discover.tailscale.running && (
        <Banner
          status="warning"
          title="Tailscale이 꺼져 있어요"
          description={`${terms.trayArea}의 Tailscale에서 ‘Connect’를 켜면 서버와 다른 컴퓨터를 찾을 수 있어요.`}
          endContent={<Button label="다시 찾기" size="sm" onClick={reload} />}
        />
      )}
      {discoverError && (
        <Banner
          status="warning"
          title="주변 기기를 찾지 못했어요"
          description={`${discoverError} 서버 주소를 직접 입력해도 돼요.`}
          endContent={<Button label="다시 찾기" size="sm" onClick={reload} />}
        />
      )}

      {choice.kind === 'ssh' ? (
        <VStack gap={3}>
          <CandidatesHeading title="찾은 서버" hint="~/.ssh/config에 등록된 서버예요." isLoading={!discover && !discoverError} />
          {!discover && !discoverError ? (
            <CandidateSkeletons />
          ) : (
            <VStack gap={2}>
              {discover?.sshHosts.map(h => (
                <CandidateCard
                  key={h.alias}
                  icon={Server}
                  title={h.alias}
                  subtitle={sshAddress(h.user, h.hostName, h.port)}
                  isSelected={choice.key === h.alias}
                  onSelect={() => setChoice({kind: 'ssh', key: h.alias})}
                  status={
                    h.peer
                      ? {online: h.peer.online, text: `${h.peer.name} · ${h.peer.online ? '온라인' : '오프라인'}`}
                      : {online: null, text: 'Tailscale 밖 주소'}
                  }
                />
              ))}
              <CandidateCard
                icon={PencilLine}
                title="직접 입력"
                subtitle="목록에 없는 서버라면 주소를 적어 주세요."
                isSelected={choice.key === MANUAL_KEY}
                onSelect={() => setChoice({kind: 'ssh', key: MANUAL_KEY})}
              />
            </VStack>
          )}
          {choice.key === MANUAL_KEY && <ManualForm manual={manual} setManual={setManual} showErrors={showErrors} />}
        </VStack>
      ) : (
        <VStack gap={3}>
          <CandidatesHeading
            title="찾은 컴퓨터"
            hint="Tailscale에 연결된 기기 중 TailBox 공유를 켠 컴퓨터예요."
            isLoading={!discover && !discoverError}
            onReload={discover ? reload : undefined}
          />
          {!discover && !discoverError ? (
            <CandidateSkeletons />
          ) : (discover?.peers.filter(p => p.tailbox).length ?? 0) === 0 ? (
            <Card variant="muted" padding={5}>
              <EmptyState
                isCompact
                icon={<Icon icon={Laptop} size="lg" color="secondary" />}
                title="공유 중인 컴퓨터가 아직 없어요"
                description="가져올 컴퓨터에서 TailBox를 열고 공유를 켜 주세요. 켜는 즉시 여기에 나타나요."
                actions={<Button label="다시 찾기" icon={<Icon icon={RefreshCw} />} onClick={reload} />}
              />
            </Card>
          ) : (
            <VStack gap={2}>
              {discover?.peers
                .filter(p => p.tailbox)
                .map(p => (
                  <CandidateCard
                    key={p.name}
                    icon={Laptop}
                    title={p.name}
                    subtitle={p.dnsName}
                    isDisabled={!p.online}
                    isSelected={choice.key === p.name}
                    onSelect={() => setChoice({kind: 'tailscale', key: p.name})}
                    status={{online: p.online, text: p.online ? '온라인 · 공유 중' : '오프라인'}}
                  />
                ))}
            </VStack>
          )}
        </VStack>
      )}
      {showErrors && choice.key === null && (
        <Text type="supporting" color="secondary">
          연결할 곳을 하나 골라 주세요.
        </Text>
      )}
    </VStack>
  );
}

function CandidatesHeading({title, hint, isLoading, onReload}: {title: string; hint: string; isLoading: boolean; onReload?: () => void}) {
  return (
    <HStack gap={2} vAlign="center">
      <StackItem size="fill">
        <VStack gap={0.5}>
          <HStack gap={2} vAlign="center">
            <Heading level={3}>{title}</Heading>
            {isLoading && <Spinner size="sm" />}
          </HStack>
          <Text type="supporting">{hint}</Text>
        </VStack>
      </StackItem>
      {onReload && (
        <IconButton label="다시 찾기" tooltip="다시 찾기" variant="ghost" size="sm" icon={<Icon icon={RefreshCw} />} onClick={onReload} />
      )}
    </HStack>
  );
}

function CandidateSkeletons() {
  return (
    <VStack gap={2}>
      {[0, 1].map(i => (
        <Skeleton key={i} height={64} index={i} />
      ))}
    </VStack>
  );
}

function CandidateCard(props: {
  icon: typeof Server;
  title: string;
  subtitle: string;
  isSelected: boolean;
  isDisabled?: boolean;
  onSelect: () => void;
  status?: {online: boolean | null; text: string};
}) {
  const {icon, title, subtitle, isSelected, isDisabled, onSelect, status} = props;
  return (
    <SelectableCard label={title} isSelected={isSelected} isDisabled={isDisabled} onChange={onSelect} padding={3}>
      <HStack gap={3} vAlign="center">
        <Icon icon={icon} color="secondary" />
        <StackItem size="fill">
          <VStack gap={0.5}>
            <Text type="label" maxLines={1}>
              {title}
            </Text>
            <Text type="supporting" maxLines={1}>
              {subtitle}
            </Text>
          </VStack>
        </StackItem>
        {status && (
          <HStack gap={1.5} vAlign="center">
            {status.online !== null && (
              <StatusDot variant={status.online ? 'success' : 'neutral'} label={status.online ? '온라인' : '오프라인'} />
            )}
            <Text type="supporting">{status.text}</Text>
          </HStack>
        )}
      </HStack>
    </SelectableCard>
  );
}

function ManualForm({manual, setManual, showErrors}: {manual: Manual; setManual: (m: Manual) => void; showErrors: boolean}) {
  const set = (k: keyof Manual) => (v: string) => setManual({...manual, [k]: v});
  const portOK = /^\d{1,5}$/.test(manual.port.trim()) && Number(manual.port) > 0 && Number(manual.port) < 65536;
  return (
    <Card variant="muted" padding={4}>
      <FormLayout defaultOptionality="optional">
        <Grid columns={{minWidth: 160}} gap={3}>
          <TextInput
            label="서버 주소"
            isRequired
            value={manual.host}
            onChange={set('host')}
            placeholder="100.64.0.10"
            hasAutoCorrect={false}
            autoCapitalize="off"
            status={showErrors && !manual.host.trim() ? {type: 'error', message: '서버 주소를 적어 주세요.'} : undefined}
          />
          <TextInput
            label="포트"
            value={manual.port}
            onChange={set('port')}
            inputMode="numeric"
            placeholder="22"
            status={!portOK ? {type: 'error', message: '1~65535 사이 숫자예요.'} : undefined}
          />
          <TextInput label="사용자" value={manual.user} onChange={set('user')} placeholder="root" autoCapitalize="off" hasAutoCorrect={false} />
        </Grid>
        <TextInput
          label="키 파일"
          value={manual.identityFile}
          onChange={set('identityFile')}
          placeholder="~/.ssh/id_ed25519"
          description="모르면 비워 두세요. 키가 없으면 다음 단계에서 비밀번호로 한 번 로그인해 만들어 드려요."
          autoCapitalize="off"
          hasAutoCorrect={false}
        />
      </FormLayout>
    </Card>
  );
}


function CheckStep(props: {
  target: Target;
  check: Check;
  retry: () => void;
  onKeyInstalled: (spec: RemoteSpec) => void;
  sshDefaults: {host: string; port?: number; user: string} | null;
}) {
  const {target, check, retry, onKeyInstalled, sshDefaults} = props;
  const ids = CHECK_STEPS[target.kind];
  const result = check.phase === 'done' ? check.result : null;
  const shown = check.phase === 'done' ? check.shown : 0;
  const settled = result !== null && shown >= result.steps.length;
  const failedIndex = result ? result.steps.findIndex(s => !s.ok) : -1;
  const failed = settled && failedIndex >= 0 ? result!.steps[failedIndex] : null;
  const activeStep = check.phase === 'failed' ? 0 : settled ? (failed ? failedIndex : ids.length) : shown;

  return (
    <VStack gap={5}>
      <StepIntro title="연결 확인">
        {target.kind === 'ssh' ? `${target.title} 서버` : target.title}에 닿는지 차례로 {settled ? '확인했어요' : '확인하고 있어요'}.
      </StepIntro>
      <Stepper activeStep={activeStep} orientation="vertical" label="연결 확인 단계" density="compact">
        {ids.map((id, i) => {
          const r = result && i < shown ? result.steps.find(s => s.id === id) : undefined;
          const isRunning = check.phase === 'running' ? i === 0 : !settled && i === shown;
          const isSkipped = settled && !r;
          return (
            <Step
              key={id}
              step={i}
              label={r?.label || CHECK_LABELS[id]}
              description={r ? r.detail : isRunning ? '확인하는 중…' : isSkipped ? '앞 단계에서 멈춰 건너뛰었어요' : undefined}
              status={r ? (r.ok ? 'success' : 'error') : undefined}
              indicator={isRunning ? <Spinner size="sm" /> : r && !r.ok ? <Icon icon={X} size="sm" /> : 'auto'}
              isDisabled={isSkipped}
              endContent={
                r ? (
                  <Text type="supporting" hasTabularNumbers>
                    {r.ms < 1000 ? `${r.ms} ms` : `${(r.ms / 1000).toFixed(1)} s`}
                  </Text>
                ) : undefined
              }
            />
          );
        })}
      </Stepper>

      {check.phase === 'failed' && (
        <Banner
          status="error"
          title="확인을 시작하지 못했어요"
          description={check.message}
          endContent={<Button label="다시 확인" size="sm" icon={<Icon icon={RefreshCw} />} onClick={retry} />}
        />
      )}
      {settled && result!.ok && (
        <Banner
          status="success"
          title="연결됐어요"
          description={
            target.kind === 'ssh'
              ? `서버의 홈 폴더는 ${result!.home}예요. 다음 단계에서 가져올 폴더를 골라요.`
              : '공유 폴더에 들어갈 수 있어요. 다음 단계에서 가져올 폴더를 골라요.'
          }
        />
      )}
      {failed && (
        <Banner
          status="error"
          title={`${failed.label || CHECK_LABELS[failed.id]} 단계에서 막혔어요`}
          description={result!.hint || failed.detail}
          endContent={<Button label="다시 확인" size="sm" icon={<Icon icon={RefreshCw} />} onClick={retry} />}
        />
      )}
      {failed?.id === 'ssh' && sshDefaults && <InstallKey defaults={sshDefaults} onInstalled={onKeyInstalled} />}
    </VStack>
  );
}

function InstallKey({defaults, onInstalled}: {defaults: {host: string; port?: number; user: string}; onInstalled: (s: RemoteSpec) => void}) {
  const [user, setUser] = useState(defaults.user);
  const [password, setPassword] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const install = async () => {
    if (!password || busy) return;
    setBusy(true);
    setError(null);
    try {
      const spec = await engine.installKey({host: defaults.host, port: defaults.port, user: user.trim() || undefined, password});
      setPassword('');
      onInstalled(spec);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card variant="muted" padding={4}>
      <VStack gap={4}>
        <HStack gap={3} vAlign="start">
          <Icon icon={KeyRound} color="secondary" />
          <StackItem size="fill">
            <VStack gap={1}>
              <Heading level={3}>비밀번호로 한 번만 로그인해 키 설치</Heading>
              <Text type="supporting">
                서버 비밀번호를 한 번 입력하면 TailBox가 이 {terms.computer} 전용 열쇠(SSH 키)를 만들어 서버에 등록해요. 비밀번호는 저장하지 않고,
                다음부터는 묻지 않아요.
              </Text>
            </VStack>
          </StackItem>
        </HStack>
        <Grid columns={{minWidth: 200}} gap={3}>
          <TextInput label="사용자" value={user} onChange={setUser} placeholder="root" autoCapitalize="off" hasAutoCorrect={false} />
          <TextInput
            label="비밀번호"
            type="password"
            value={password}
            onChange={setPassword}
            onEnter={install}
            autoComplete="current-password"
            hasAutoFocus
            status={error ? {type: 'error', message: error} : undefined}
          />
        </Grid>
        <HStack gap={2} hAlign="between" vAlign="center" wrap="wrap">
          <Text type="supporting">
            <Code>{sshAddress(user, defaults.host, defaults.port)}</Code>에 키를 추가해요.
          </Text>
          <Button label="키 설치하고 다시 확인" variant="primary" isLoading={busy} isDisabled={!password} onClick={install} />
        </HStack>
      </VStack>
    </Card>
  );
}


function FolderStep(props: {
  target: Target;
  path: string;
  setPath: (p: string) => void;
  home: string;
  name: string;
  setName: (n: string) => void;
  customLocal: string | null;
  setCustomLocal: (p: string | null) => void;
  createError: string | null;
}) {
  const {target, path, setPath, home, name, setName, customLocal, setCustomLocal, createError} = props;
  const [listing, setListing] = useState<{path: string; entries: ListEntry[]} | null>(null);
  const [listError, setListError] = useState<string | null>(null);
  const [size, setSize] = useState<{path: string; value: RemoteSize} | null>(null);
  const [picking, setPicking] = useState(false);

  useEffect(() => {
    let live = true;
    setListError(null);
    engine
      .remoteList(remoteFor(target, path), path)
      .then(r => live && setListing({path, entries: r.entries.filter(e => e.t === 'd')}))
      .catch(e => live && setListError(errorMessage(e)));
    const t = window.setTimeout(() => {
      engine
        .remoteSize(remoteFor(target, path), path)
        .then(value => live && setSize({path, value}))
        .catch(() => {});
    }, 250);
    return () => {
      live = false;
      window.clearTimeout(t);
    };
  }, [target, path]);

  const crumbs = path === '/' ? [''] : path.split('/');
  const sizeHere = size?.path === path ? size.value : null;
  const firstSyncSec = sizeHere ? sizeHere.bytes / LINK_BYTES_PER_SEC : 0;
  const local = customLocal ?? defaultLocal(name.trim() || target.title);
  const where = target.kind === 'ssh' ? '서버' : peerNameFromURL(target.url);

  const pickLocal = async () => {
    setPicking(true);
    try {
      const r = await engine.pickFolder();
      if ('path' in r) setCustomLocal(r.path);
    } finally {
      setPicking(false);
    }
  };

  return (
    <VStack gap={6}>
      <StepIntro title="가져올 폴더">{where}의 어느 폴더를 이 {terms.computer}의 어느 폴더와 맞출지 정해요.</StepIntro>

      <VStack gap={3}>
        <Heading level={3}>{target.kind === 'ssh' ? '서버 폴더' : '공유 폴더'}</Heading>
        <Card padding={0}>
          <VStack gap={0}>
            <HStack gap={2} vAlign="center" padding={2} paddingInlineStart={3}>
              <IconButton
                label="상위 폴더"
                tooltip="상위 폴더"
                variant="ghost"
                size="sm"
                isDisabled={path === '/' || path === ''}
                icon={<Icon icon={CornerLeftUp} />}
                onClick={() => setPath(parentPath(path) || '/')}
              />
              <StackItem size="fill">
                <Breadcrumbs variant="supporting">
                  {crumbs.map((seg, i) => {
                    const to = i === 0 ? '/' : crumbs.slice(0, i + 1).join('/');
                    return (
                      <BreadcrumbItem key={to} onClick={to === path ? undefined : () => setPath(to)}>
                        {i === 0 ? target.title : seg}
                      </BreadcrumbItem>
                    );
                  })}
                </Breadcrumbs>
              </StackItem>
              {path !== home && target.kind === 'ssh' && <Button label="홈" size="sm" variant="ghost" onClick={() => setPath(home)} />}
            </HStack>
            <ScrollableArea label="하위 폴더" height={208}>
              {listError ? (
                <Center height={200} padding={4}>
                  <Text type="supporting">{listError}</Text>
                </Center>
              ) : !listing || listing.path !== path ? (
                <Center height={200}>
                  <Spinner />
                </Center>
              ) : listing.entries.length === 0 ? (
                <Center height={200} padding={4}>
                  <Text type="supporting">하위 폴더가 없어요. 이 폴더를 그대로 가져와도 돼요.</Text>
                </Center>
              ) : (
                <List density="compact" hasDividers>
                  {listing.entries.map(e => (
                    <ListItem
                      key={e.name}
                      label={e.name}
                      startContent={<Icon icon={Folder} color="secondary" />}
                      endContent={<Icon icon={ChevronRight} size="sm" color="secondary" />}
                      onClick={() => setPath(path === '/' ? `/${e.name}` : `${path}/${e.name}`)}
                    />
                  ))}
                </List>
              )}
            </ScrollableArea>
          </VStack>
        </Card>
        <HStack gap={2} vAlign="center" wrap="wrap">
          <Icon icon={FolderOpen} size="sm" color="secondary" />
          <Text type="label">
            <Code>{path}</Code>
          </Text>
          {sizeHere ? (
            <Text type="supporting">
              파일 {formatCount(sizeHere.files)}개 · {formatBytes(sizeHere.bytes)} · 처음 동기화 {formatDuration(firstSyncSec)}
            </Text>
          ) : (
            <HStack gap={1} vAlign="center">
              <Spinner size="sm" />
              <Text type="supporting">크기를 재는 중…</Text>
            </HStack>
          )}
        </HStack>
        {sizeHere && firstSyncSec > LARGE_FIRST_SYNC_SEC && (
          <Banner
            status="warning"
            title={`큰 폴더예요. 처음 동기화에 ${formatDuration(firstSyncSec)} 걸려요`}
            description={`연결 속도(약 11 MB/s) 기준이에요. 받는 동안에도 ${terms.computerTopic} 그대로 쓸 수 있고, 받은 파일부터 바로 열려요. 꼭 필요한 하위 폴더만 고르면 훨씬 빨라져요.`}
          />
        )}
      </VStack>

      <VStack gap={3}>
        <Heading level={3}>이 {terms.computer}</Heading>
        <FormLayout>
          <TextInput label="드라이브 이름" value={name} onChange={setName} placeholder={target.title} description="목록과 활동 기록에 보이는 이름이에요." />
          <HStack gap={2} vAlign="end">
            <StackItem size="fill">
              <TextInput
                label={`이 ${terms.computer}의 폴더`}
                value={local}
                isReadOnly
                description={`${terms.fileManager}에서 이 폴더를 열면 서버의 파일이 보여요. 없으면 새로 만들어요.`}
              />
            </StackItem>
          </HStack>
          <HStack gap={2}>
            <Button label="다른 폴더 고르기…" icon={<Icon icon={FolderOpen} />} isLoading={picking} onClick={pickLocal} />
            {customLocal && <Button label="기본 위치로" variant="ghost" onClick={() => setCustomLocal(null)} />}
          </HStack>
        </FormLayout>
      </VStack>

      {createError && <Banner status="error" title="드라이브를 만들지 못했어요" description={createError} />}
    </VStack>
  );
}


function DoneStep({drive}: {drive: Drive}) {
  return (
    <Center padding={6}>
      <VStack gap={6} hAlign="center" maxWidth={520}>
        <Icon icon={CircleCheckBig} size="lg" color="success" />
        <VStack gap={2} hAlign="center">
          <Heading level={2} justify="center">
            ‘{drive.name}’ 드라이브를 연결했어요
          </Heading>
          <Text color="secondary" justify="center">
            첫 동기화를 시작했어요. 받는 동안에도 받은 파일부터 바로 열 수 있어요.
          </Text>
        </VStack>
        <Button
          label={`${terms.fileManager}에서 열기`}
          variant="primary"
          size="lg"
          icon={<Icon icon={FolderOpen} />}
          clickAction={async () => {
            await engine.open(drive.local);
          }}
        />
        <Card variant="muted" padding={4}>
          <HStack gap={3} vAlign="start">
            <Icon icon={Lightbulb} color="secondary" />
            <VStack gap={1}>
              <Text type="label">
                {terms.fileManager} {terms.sidebar}에 두면 더 편해요
              </Text>
              <Text type="supporting">
                {terms.fileManager}에서 <Code>{drive.local}</Code> 폴더를 {terms.pinTarget}로 끌어다 놓으세요. 언제든 한 번에 열 수 있어요.
              </Text>
            </VStack>
          </HStack>
        </Card>
      </VStack>
    </Center>
  );
}
