import {useEffect, useRef, useState, type ReactNode} from 'react';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {Banner} from '@astryxdesign/core/Banner';
import {Button} from '@astryxdesign/core/Button';
import {Card} from '@astryxdesign/core/Card';
import {Collapsible} from '@astryxdesign/core/Collapsible';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {Grid} from '@astryxdesign/core/Grid';
import {Icon} from '@astryxdesign/core/Icon';
import {IconButton} from '@astryxdesign/core/IconButton';
import {List, ListItem} from '@astryxdesign/core/List';
import {MoreMenu} from '@astryxdesign/core/MoreMenu';
import {ProgressBar} from '@astryxdesign/core/ProgressBar';
import {Spinner} from '@astryxdesign/core/Spinner';
import {HStack, StackItem, VStack} from '@astryxdesign/core/Stack';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {Heading, Text} from '@astryxdesign/core/Text';
import {Timestamp} from '@astryxdesign/core/Timestamp';
import {useToast} from '@astryxdesign/core/Toast';
import {
  ArrowDown,
  ArrowUp,
  CircleAlert,
  CopyPlus,
  EyeOff,
  FolderOpen,
  Gauge,
  Laptop,
  Pause,
  Play,
  RefreshCw,
  Server,
  Trash2,
  Unlink,
} from 'lucide-react';
import {engine, errorMessage} from '../api/client';
import type {AttentionKind, Drive, SpeedtestResult} from '../api/types';
import {baseName, formatBytes, formatCount, formatRate, parentPath, remoteLabel} from '../lib/format';
import {DRIVE_STATE} from './driveState';
import {terms} from '../lib/platform';

export function DriveCard({drive, refresh}: {drive: Drive; refresh: () => void}) {
  const toast = useToast();
  const [confirmingRemove, setConfirmingRemove] = useState(false);
  const [speedtestOpen, setSpeedtestOpen] = useState(false);

  const act = async (fn: () => Promise<unknown>, done?: string) => {
    try {
      await fn();
      if (done) toast({body: done});
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
    refresh();
  };
  const open = (path: string) => act(() => engine.open(path));
  const isPaused = drive.state === 'paused';

  return (
    <Card padding={4}>
      <VStack gap={3}>
        <HStack gap={3} vAlign="start">
          <Icon icon={drive.remote.kind === 'ssh' ? Server : Laptop} size="lg" color="secondary" />
          <StackItem size="fill">
            <VStack gap={1}>
              <Heading level={3} maxLines={1}>
                {drive.name}
              </Heading>
              <Text type="supporting" maxLines={1}>
                {remoteLabel(drive.remote)} · 파일 {formatCount(drive.files)}개 · {formatBytes(drive.bytes)}
              </Text>
              <StatusLine drive={drive} />
            </VStack>
          </StackItem>
          <HStack gap={1} vAlign="center">
            <Button label={`${terms.fileManager}에서 열기`} size="sm" icon={<Icon icon={FolderOpen} />} onClick={() => open(drive.local)} />
            <MoreMenu
              size="sm"
              label={`${drive.name} 메뉴`}
              alignment="end"
              items={[
                {label: '지금 동기화', icon: <Icon icon={RefreshCw} />, isDisabled: isPaused, onClick: () => act(() => engine.sync(drive.id))},
                isPaused
                  ? {label: '다시 시작', icon: <Icon icon={Play} />, onClick: () => act(() => engine.patchDrive(drive.id, {paused: false}))}
                  : {label: '일시정지', icon: <Icon icon={Pause} />, onClick: () => act(() => engine.patchDrive(drive.id, {paused: true}))},
                {label: '속도 측정', icon: <Icon icon={Gauge} />, onClick: () => setSpeedtestOpen(true)},
                {
                  label: '휴지통 열기',
                  description: '동기화로 지워지거나 바뀐 파일',
                  icon: <Icon icon={Trash2} />,
                  onClick: () => act(() => engine.openTrash(drive.id)),
                },
                {type: 'divider'},
                {label: '연결 해제…', icon: <Icon icon={Unlink} />, variant: 'destructive', onClick: () => setConfirmingRemove(true)},
              ]}
            />
          </HStack>
        </HStack>

        {drive.state === 'syncing' && drive.transfers.length > 0 && <Transfers drive={drive} />}

        {drive.state === 'error' && (
          <Banner
            status="error"
            title="동기화가 멈췄어요"
            description={drive.message}
            endContent={<Button label="다시 시도" size="sm" clickAction={() => act(() => engine.sync(drive.id))} />}
          />
        )}

        {drive.pendingDeletes && (
          <Banner
            status="warning"
            collapsible={false}
            title={
              drive.pendingDeletes.side === 'local'
                ? `이 ${terms.computer}에서 파일 ${formatCount(drive.pendingDeletes.count)}개가 지워졌어요`
                : `서버에서 파일 ${formatCount(drive.pendingDeletes.count)}개가 지워졌어요`
            }
            description={
              drive.pendingDeletes.side === 'local'
                ? '한꺼번에 많이 지워져서 서버 쪽은 아직 그대로 두었어요. 지워도 서버의 휴지통(.tailbox/trash)에 남아요. 실수였다면 되돌리기를 누르세요. 서버에서 다시 받아 와요.'
                : `한꺼번에 많이 지워져서 이 ${terms.computer} 쪽은 아직 그대로 두었어요. 지워도 ${terms.computer}의 휴지통으로 옮겨져요. 되돌리기를 누르면 이 ${terms.computer}의 파일을 서버에 다시 올려요.`
            }>
            <HStack gap={2} hAlign="end">
              <Button label="되돌리기" clickAction={() => act(() => engine.confirmDeletes(drive.id, false), '파일을 되살리는 중이에요')} />
              <Button
                label="삭제 진행"
                variant="destructive"
                clickAction={() => act(() => engine.confirmDeletes(drive.id, true), '삭제를 진행했어요')}
              />
            </HStack>
          </Banner>
        )}

        {drive.attention && drive.attention.kind !== 'deletes' && (
          <Banner
            status="warning"
            collapsible={false}
            title={ATTENTION_TITLE[drive.attention.kind]}
            description={`${drive.attention.message} 새로 합치기는 양쪽 파일을 모두 모으고, 아무것도 지우지 않아요.`}>
            <HStack gap={2} hAlign="end">
              <Button label="연결 해제" onClick={() => setConfirmingRemove(true)} />
              <Button label="새로 합치기" variant="primary" clickAction={() => act(() => engine.reset(drive.id), '양쪽을 새로 합치고 있어요')} />
            </HStack>
          </Banner>
        )}

        {drive.failures.length > 0 && (
          <IssueList
            icon={CircleAlert}
            tone="error"
            title={`동기화하지 못한 파일 ${formatCount(drive.failures.length)}개`}
            note="TailBox가 잠시 뒤 저절로 다시 시도해요.">
            {drive.failures.map(f => (
              <ListItem
                key={f.path}
                label={f.path}
                description={f.error}
                endContent={
                  <Text type="supporting">
                    <Timestamp value={f.retryAt} format="relative" isLive /> 재시도
                  </Text>
                }
              />
            ))}
          </IssueList>
        )}

        {drive.conflicts.length > 0 && (
          <IssueList
            icon={CopyPlus}
            tone="warning"
            title={`충돌 사본 ${drive.conflicts.length}개`}
            note={`같은 파일이 양쪽에서 동시에 바뀌어서, 이 ${terms.computer}의 버전을 이름에 ‘conflict’를 붙인 사본으로 남겼어요. 맞는 쪽을 남기고 나머지는 지우면 돼요.`}>
            {drive.conflicts.map(p => (
              <ListItem
                key={p}
                label={baseName(p)}
                description={parentPath(p) || '최상위 폴더'}
                endContent={
                  <IconButton
                    label={`${terms.fileManager}에서 보기`}
                    tooltip={`${terms.fileManager}에서 보기`}
                    variant="ghost"
                    size="sm"
                    icon={<Icon icon={FolderOpen} />}
                    onClick={() => open(parentPath(p) ? `${drive.local}/${parentPath(p)}` : drive.local)}
                  />
                }
              />
            ))}
          </IssueList>
        )}

        {drive.skipped.length > 0 && (
          <IssueList
            icon={EyeOff}
            tone="secondary"
            title={`동기화하지 않는 항목 ${formatCount(drive.skipped.length)}개`}
            note="이름이 다른 파일과 겹치거나(대소문자, 한글 자모 차이) 바로가기(심볼릭 링크)라서 건너뛰었어요. 이름을 바꾸면 다시 동기화돼요.">
            {drive.skipped.map(p => (
              <ListItem key={p} label={baseName(p)} description={parentPath(p) || '최상위 폴더'} />
            ))}
          </IssueList>
        )}
      </VStack>

      <AlertDialog
        isOpen={confirmingRemove}
        onOpenChange={setConfirmingRemove}
        title={`‘${drive.name}’ 연결을 해제할까요?`}
        description={`동기화만 멈춰요. 이 ${terms.computer}의 ${drive.local} 폴더와 ${remoteLabel(drive.remote)}의 파일은 둘 다 그대로 남아요.`}
        cancelLabel="취소"
        actionLabel="연결 해제"
        onAction={() => {
          setConfirmingRemove(false);
          return act(() => engine.deleteDrive(drive.id), `‘${drive.name}’ 연결을 해제했어요. 파일은 그대로예요.`);
        }}
      />
      {speedtestOpen && <SpeedtestDialog drive={drive} onClose={() => setSpeedtestOpen(false)} />}
    </Card>
  );
}

const ATTENTION_TITLE: Record<Exclude<AttentionKind, 'deletes'>, string> = {
  local_changed: `이 ${terms.computer}의 폴더가 바뀌었어요`,
  remote_changed: '서버 폴더가 바뀌었어요',
  not_initialized: '아직 한 번도 합치지 않은 폴더예요',
};

function IssueList(props: {
  icon: typeof CopyPlus;
  tone: 'warning' | 'error' | 'secondary';
  title: string;
  note: string;
  children: ReactNode;
}) {
  return (
    <Collapsible
      defaultIsOpen={false}
      trigger={
        <HStack gap={2} vAlign="center">
          <Icon icon={props.icon} size="sm" color={props.tone} />
          <Text type="label">{props.title}</Text>
        </HStack>
      }>
      <VStack gap={2} paddingBlockStart={2}>
        <Text type="supporting">{props.note}</Text>
        <List density="compact" hasDividers edge="flush">
          {props.children}
        </List>
      </VStack>
    </Collapsible>
  );
}

function StatusLine({drive}: {drive: Drive}) {
  const ui = DRIVE_STATE[drive.state];
  return (
    <HStack gap={2} vAlign="center" wrap="wrap">
      <StatusDot variant={ui.dot} label={ui.label} isPulsing={ui.isPulsing} />
      <Text type="label">{ui.label}</Text>
      {drive.state === 'syncing' ? (
        <>
          {drive.queue > 0 && <Text type="supporting">{formatCount(drive.queue)}개 남음</Text>}
          <Rate icon={ArrowDown} label="받는 속도" value={drive.rate.down} />
          <Rate icon={ArrowUp} label="보내는 속도" value={drive.rate.up} />
        </>
      ) : drive.state === 'idle' || drive.state === 'paused' ? (
        drive.lastSync && (
          <Text type="supporting">
            <Timestamp value={drive.lastSync} format="relative" isLive /> 동기화
          </Text>
        )
      ) : drive.state === 'connecting' ? (
        drive.message && <Text type="supporting">{drive.message}</Text>
      ) : null}
    </HStack>
  );
}

function Rate({icon, label, value}: {icon: typeof ArrowDown; label: string; value: number}) {
  return (
    <HStack gap={0.5} vAlign="center">
      <Icon icon={icon} size="xsm" color="secondary" aria-label={label} />
      <Text type="supporting" hasTabularNumbers>
        {formatRate(value)}
      </Text>
    </HStack>
  );
}

function Transfers({drive}: {drive: Drive}) {
  const done = drive.transfers.reduce((a, t) => a + t.done, 0);
  const total = drive.transfers.reduce((a, t) => a + t.total, 0);
  return (
    <VStack gap={2}>
      <ProgressBar label="지금 전송 중인 파일" isLabelHidden value={done} max={Math.max(total, 1)} />
      <VStack gap={1}>
        {drive.transfers.slice(0, 3).map(t => (
          <HStack key={t.path} gap={2} vAlign="center">
            <Icon icon={t.dir === 'down' ? ArrowDown : ArrowUp} size="xsm" color="secondary" />
            <StackItem size="fill">
              <Text type="supporting" maxLines={1}>
                {t.path}
              </Text>
            </StackItem>
            <Text type="supporting" hasTabularNumbers>
              {formatBytes(t.done)} / {formatBytes(t.total)}
            </Text>
          </HStack>
        ))}
      </VStack>
    </VStack>
  );
}

type Speed = {phase: 'running'} | {phase: 'done'; result: SpeedtestResult} | {phase: 'failed'; message: string};

function SpeedtestDialog({drive, onClose}: {drive: Drive; onClose: () => void}) {
  const [speed, setSpeed] = useState<Speed>({phase: 'running'});
  const started = useRef(false);
  const run = () => {
    setSpeed({phase: 'running'});
    engine
      .speedtest(drive.id)
      .then(result => setSpeed({phase: 'done', result}))
      .catch(e => setSpeed({phase: 'failed', message: errorMessage(e)}));
  };
  useEffect(() => {
    if (started.current) return;
    started.current = true;
    run();
  });

  return (
    <Dialog isOpen onOpenChange={open => !open && onClose()} width={480}>
      <DialogHeader title="속도 측정" subtitle={`${drive.name} · ${remoteLabel(drive.remote)}`} onOpenChange={open => !open && onClose()} />
      <VStack gap={4} padding={4}>
        {speed.phase === 'running' ? (
          <HStack gap={3} vAlign="center" paddingBlock={6} hAlign="center">
            <Spinner size="lg" />
            <Text color="secondary">16 MB를 주고받으며 재고 있어요. 10초쯤 걸려요.</Text>
          </HStack>
        ) : speed.phase === 'failed' ? (
          <Banner status="error" title="측정하지 못했어요" description={speed.message} />
        ) : (
          <>
            <Grid columns={2} gap={3}>
              <Metric label="받기" value={`${speed.result.downMBps.toFixed(1)} MB/s`} />
              <Metric label="보내기" value={`${speed.result.upMBps.toFixed(1)} MB/s`} />
              <Metric label="응답 시간" value={`${Math.round(speed.result.rttMs)} ms`} />
              <Metric
                label="경로"
                value={speed.result.path === 'direct' ? '직접 연결' : '릴레이 경유'}
                detail={speed.result.viaIP}
              />
            </Grid>
            <Banner
              status={speed.result.path === 'direct' ? 'success' : 'warning'}
              title={speed.result.path === 'direct' ? '진단 결과' : '더 빨라질 수 있어요'}
              description={speed.result.verdict}
            />
          </>
        )}
        <HStack gap={2} hAlign="end">
          <Button label="다시 측정" isDisabled={speed.phase === 'running'} onClick={run} />
          <Button label="닫기" variant="primary" onClick={onClose} />
        </HStack>
      </VStack>
    </Dialog>
  );
}

function Metric({label, value, detail}: {label: string; value: string; detail?: string}) {
  return (
    <Card variant="muted" padding={3}>
      <VStack gap={0.5}>
        <Text type="supporting">{label}</Text>
        <Text type="large" weight="semibold" hasTabularNumbers>
          {value}
        </Text>
        {detail && (
          <Text type="supporting" maxLines={1}>
            {detail}
          </Text>
        )}
      </VStack>
    </Card>
  );
}
