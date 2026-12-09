import {useCallback, useEffect, useMemo, useRef, useState} from 'react';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {AppShell} from '@astryxdesign/core/AppShell';
import {BreadcrumbItem, Breadcrumbs} from '@astryxdesign/core/Breadcrumbs';
import {Button} from '@astryxdesign/core/Button';
import {Card} from '@astryxdesign/core/Card';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Icon} from '@astryxdesign/core/Icon';
import {IconButton} from '@astryxdesign/core/IconButton';
import {Layout, LayoutContent, LayoutHeader} from '@astryxdesign/core/Layout';
import {Lightbox} from '@astryxdesign/core/Lightbox';
import {List, ListItem} from '@astryxdesign/core/List';
import {MoreMenu} from '@astryxdesign/core/MoreMenu';
import {ProgressBar} from '@astryxdesign/core/ProgressBar';
import {Skeleton} from '@astryxdesign/core/Skeleton';
import {HStack, StackItem, VStack} from '@astryxdesign/core/Stack';
import {Heading, Text} from '@astryxdesign/core/Text';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Timestamp} from '@astryxdesign/core/Timestamp';
import {useToast} from '@astryxdesign/core/Toast';
import {TopNav, TopNavHeading} from '@astryxdesign/core/TopNav';
import {
  Download,
  File,
  FileArchive,
  FileAudio,
  FileCode,
  FileImage,
  FileSpreadsheet,
  FileText,
  FileVideo,
  Folder,
  FolderPlus,
  House,
  LogOut,
  Pencil,
  Presentation,
  Trash2,
  Upload,
} from 'lucide-react';
import {ApiRequestError, errorMessage, files, logout} from '../api/client';
import type {ListEntry} from '../api/types';
import {formatBytes, isImage, joinPath, nameProblem, uniqueName} from '../lib/format';
import {navigate, useHashRoute} from '../lib/useHashRoute';
import {LogoTile} from '../ui/Logo';


type Listing =
  | {phase: 'loading'; path: string}
  | {phase: 'ready'; path: string; entries: ListEntry[]}
  | {phase: 'failed'; path: string; message: string};

type Upload = {
  id: number;
  name: string;
  dir: string;
  size: number;
  sent: number;
  state: 'queued' | 'uploading' | 'done' | 'failed';
  error?: string;
};

type DialogState =
  | {kind: 'none'}
  | {kind: 'mkdir'}
  | {kind: 'rename'; entry: ListEntry}
  | {kind: 'delete'; entry: ListEntry};

const ICON_BY_EXT: Array<[RegExp, typeof File]> = [
  [/\.(png|jpe?g|gif|webp|heic|avif|svg|tiff?)$/i, FileImage],
  [/\.(mp4|mov|m4v|webm|mkv)$/i, FileVideo],
  [/\.(mp3|m4a|wav|flac|aac)$/i, FileAudio],
  [/\.(zip|tar|gz|tgz|7z|rar)$/i, FileArchive],
  [/\.(xlsx?|csv|numbers|tsv)$/i, FileSpreadsheet],
  [/\.(key|pptx?)$/i, Presentation],
  [/\.(py|ts|tsx|js|go|rs|c|cpp|h|sh|json|ya?ml|ipynb|bib|tex)$/i, FileCode],
  [/\.(pdf|txt|md|docx?|pages|rtf|hwp|hwpx)$/i, FileText],
];
const iconFor = (e: ListEntry) => (e.t === 'd' ? Folder : (ICON_BY_EXT.find(([re]) => re.test(e.name))?.[1] ?? File));

function countLabel(entries: ListEntry[]) {
  const dirs = entries.filter(e => e.t === 'd').length;
  const fileCount = entries.length - dirs;
  const parts = [dirs && `폴더 ${dirs}개`, fileCount && `파일 ${fileCount}개`].filter(Boolean);
  return parts.length ? parts.join(' · ') : '비어 있음';
}

const NO_ENTRIES: ListEntry[] = [];
const nsToSeconds = (ns?: number) => (ns ? Math.floor(ns / 1e9) : 0);


export default function FilesApp(props: {
  name: string;
  user: string;
  readOnly: boolean;
  canLogout: boolean;
  /** the session ended: run whoami again, which shows the login screen */
  onSignedOut: () => void;
}) {
  const {name, user, readOnly, canLogout, onSignedOut} = props;
  const path = useHashRoute();
  const toast = useToast();
  const [listing, setListing] = useState<Listing>({phase: 'loading', path});
  const [uploads, setUploads] = useState<Upload[]>([]);
  const [dialog, setDialog] = useState<DialogState>({kind: 'none'});
  const [preview, setPreview] = useState<ListEntry | null>(null);
  const pickerRef = useRef<HTMLInputElement>(null);
  const queueRef = useRef<{upload: Upload; file: File}[]>([]);
  const running = useRef(false);
  const currentPath = useRef(path);
  currentPath.current = path;

  const load = useCallback(
    (p: string, quiet = false) => {
      if (!quiet) setListing({phase: 'loading', path: p});
      files
        .list(p)
        .then(r => setListing({phase: 'ready', path: p, entries: r.entries}))
        .catch(e => {
          if (canLogout && e instanceof ApiRequestError && e.status === 401) onSignedOut();
          else setListing({phase: 'failed', path: p, message: errorMessage(e)});
        });
    },
    [canLogout, onSignedOut],
  );
  useEffect(() => load(path), [path, load]);

  const entries = listing.phase === 'ready' ? listing.entries : NO_ENTRIES;
  const taken = useMemo(() => new Set(entries.map(e => e.name)), [entries]);
  const images = entries.filter(e => e.t === 'f' && isImage(e.name));

  const patchUpload = (id: number, patch: Partial<Upload>) =>
    setUploads(us => us.map(u => (u.id === id ? {...u, ...patch} : u)));

  const drain = async () => {
    if (running.current) return;
    running.current = true;
    while (queueRef.current.length) {
      const {upload, file} = queueRef.current.shift()!;
      patchUpload(upload.id, {state: 'uploading'});
      try {
        await files.upload(joinPath(upload.dir, upload.name), file, sent => patchUpload(upload.id, {sent})).done;
        patchUpload(upload.id, {state: 'done', sent: upload.size});
      } catch (e) {
        const msg = e instanceof ApiRequestError && e.code === 'precondition' ? '같은 이름의 파일이 생겨서 올리지 않았어요' : errorMessage(e);
        patchUpload(upload.id, {state: 'failed', error: msg});
      }
      load(currentPath.current, true);
    }
    running.current = false;
  };

  const startUploads = (list: FileList | null) => {
    if (!list?.length) return;
    const names = new Set(taken);
    const added = [...list].map((file, i) => {
      const finalName = uniqueName(file.name.normalize('NFC'), names);
      names.add(finalName);
      return {upload: {id: Date.now() + i, name: finalName, dir: path, size: file.size, sent: 0, state: 'queued' as const}, file};
    });
    queueRef.current.push(...added);
    setUploads(us => [...us.filter(u => u.state !== 'done'), ...added.map(a => a.upload)]);
    void drain();
  };

  const settledClean = uploads.length > 0 && uploads.every(u => u.state === 'done');
  useEffect(() => {
    if (!settledClean) return;
    const t = window.setTimeout(() => setUploads([]), 4000);
    return () => window.clearTimeout(t);
  }, [settledClean]);

  const crumbs = path ? path.split('/') : [];

  return (
    <AppShell
      variant="surface"
      topNav={
        <TopNav
          heading={
            <TopNavHeading
              logo={<LogoTile size={28} />}
              heading={name}
              subheading={user ? `${user}로 접속` : readOnly ? '내려받기 전용' : undefined}
              headingHref="#/"
            />
          }
          endContent={
            <HStack gap={2} vAlign="center">
              {!readOnly && (
                <>
                  <IconButton
                    label="새 폴더"
                    tooltip="새 폴더"
                    variant="ghost"
                    icon={<Icon icon={FolderPlus} />}
                    onClick={() => setDialog({kind: 'mkdir'})}
                  />
                  <Button label="올리기" variant="primary" icon={<Icon icon={Upload} />} onClick={() => pickerRef.current?.click()} />
                </>
              )}
              {canLogout && (
                <Button
                  label="로그아웃"
                  variant="ghost"
                  icon={<Icon icon={LogOut} />}
                  onClick={() => logout().catch(() => undefined).then(onSignedOut)}
                />
              )}
            </HStack>
          }
        />
      }>
      {!readOnly && (
        <input
          ref={pickerRef}
          type="file"
          multiple
          hidden
          onChange={e => {
            startUploads(e.currentTarget.files);
            e.currentTarget.value = '';
          }}
        />
      )}
      <Layout
        height="fill"
        contentWidth={880}
        padding={4}
        header={
          <LayoutHeader>
            <VStack gap={1}>
              <Breadcrumbs>
                <BreadcrumbItem startIcon={<Icon icon={House} size="sm" />} onClick={path ? () => navigate('') : undefined}>
                  홈
                </BreadcrumbItem>
                {crumbs.map((seg, i) => {
                  const to = crumbs.slice(0, i + 1).join('/');
                  return (
                    <BreadcrumbItem key={to} onClick={to === path ? undefined : () => navigate(to)}>
                      {seg}
                    </BreadcrumbItem>
                  );
                })}
              </Breadcrumbs>
              {listing.phase === 'ready' && (
                <Text type="supporting">
                  {countLabel(entries)}
                </Text>
              )}
            </VStack>
          </LayoutHeader>
        }
        content={
          <LayoutContent>
            <VStack gap={4}>
              {uploads.length > 0 && <UploadPanel uploads={uploads} onClear={() => setUploads(us => us.filter(u => u.state === 'uploading' || u.state === 'queued'))} />}
              {listing.phase === 'loading' ? (
                <VStack gap={2}>
                  {[0, 1, 2, 3, 4].map(i => (
                    <Skeleton key={i} height={52} index={i} />
                  ))}
                </VStack>
              ) : listing.phase === 'failed' ? (
                <EmptyState
                  icon={<Icon icon="error" size="lg" color="error" />}
                  title="폴더를 열지 못했어요"
                  description={listing.message}
                  actions={
                    <>
                      <Button label="다시 시도" variant="primary" onClick={() => load(path)} />
                      {path && <Button label="홈으로" onClick={() => navigate('')} />}
                    </>
                  }
                />
              ) : entries.length === 0 ? (
                <EmptyState
                  icon={<Icon icon={Folder} size="lg" color="secondary" />}
                  title="빈 폴더예요"
                  description={readOnly ? '이 폴더에는 아직 파일이 없어요.' : '파일을 올리면 공유한 Mac의 이 폴더에 바로 저장돼요.'}
                  actions={
                    readOnly ? undefined : (
                      <Button label="파일 올리기" variant="primary" icon={<Icon icon={Upload} />} onClick={() => pickerRef.current?.click()} />
                    )
                  }
                />
              ) : (
                <List hasDividers density="spacious" edge="flush">
                  {entries.map(e => {
                    const p = joinPath(path, e.name);
                    const isDir = e.t === 'd';
                    const canPreview = !isDir && isImage(e.name);
                    return (
                      <ListItem
                        key={e.name}
                        label={e.name}
                        description={
                          <Text type="supporting">
                            {!isDir && `${formatBytes(e.s ?? 0)} · `}
                            {e.m ? <Timestamp value={nsToSeconds(e.m)} format="auto" hasTooltip={false} /> : null}
                          </Text>
                        }
                        startContent={<Icon icon={iconFor(e)} color={isDir ? 'accent' : 'secondary'} />}
                        href={isDir || canPreview ? undefined : files.fileURL(p, true)}
                        onClick={isDir ? () => navigate(p) : canPreview ? () => setPreview(e) : undefined}
                        endContent={
                          readOnly && isDir ? undefined : (
                            <MoreMenu
                              label={`${e.name} 메뉴`}
                              alignment="end"
                              presentation="adaptive"
                              items={[
                                ...(isDir ? [] : [{label: '내려받기', icon: <Icon icon={Download} />, href: files.fileURL(p, true)}]),
                                ...(readOnly
                                  ? []
                                  : [
                                      {label: '이름 바꾸기', icon: <Icon icon={Pencil} />, onClick: () => setDialog({kind: 'rename', entry: e})},
                                      {type: 'divider' as const},
                                      {label: '삭제', icon: <Icon icon={Trash2} />, variant: 'destructive' as const, onClick: () => setDialog({kind: 'delete', entry: e})},
                                    ]),
                              ]}
                            />
                          )
                        }
                      />
                    );
                  })}
                </List>
              )}
            </VStack>
          </LayoutContent>
        }
      />

      {preview && (
        <Lightbox
          isOpen
          onOpenChange={open => !open && setPreview(null)}
          hasZoom
          media={images.map(img => ({src: files.fileURL(joinPath(path, img.name)), alt: img.name, caption: img.name}))}
          index={Math.max(0, images.findIndex(i => i.name === preview.name))}
          onIndexChange={i => setPreview(images[i] ?? null)}
        />
      )}

      {dialog.kind === 'mkdir' && (
        <NameDialog
          title="새 폴더"
          actionLabel="만들기"
          initial=""
          taken={taken}
          onClose={() => setDialog({kind: 'none'})}
          onSubmit={async n => {
            await files.mkdir(joinPath(path, n));
            load(path, true);
            toast({body: `‘${n}’ 폴더를 만들었어요`});
          }}
        />
      )}
      {dialog.kind === 'rename' && (
        <NameDialog
          title="이름 바꾸기"
          actionLabel="바꾸기"
          initial={dialog.entry.name}
          taken={new Set([...taken].filter(n => n !== dialog.entry.name))}
          onClose={() => setDialog({kind: 'none'})}
          onSubmit={async n => {
            if (n === dialog.entry.name) return;
            await files.move(joinPath(path, dialog.entry.name), joinPath(path, n));
            load(path, true);
            toast({body: '이름을 바꿨어요'});
          }}
        />
      )}
      <AlertDialog
        isOpen={dialog.kind === 'delete'}
        onOpenChange={open => !open && setDialog({kind: 'none'})}
        title={dialog.kind === 'delete' ? `‘${dialog.entry.name}’ ${dialog.entry.t === 'd' ? '폴더를' : '파일을'} 삭제할까요?` : ''}
        description={`${name}의 휴지통(.tailbox/trash)으로 옮겨져서, 필요하면 그 Mac에서 되살릴 수 있어요.${
          dialog.kind === 'delete' && dialog.entry.t === 'd' ? ' 폴더 안의 파일도 함께 옮겨져요.' : ''
        }`}
        cancelLabel="취소"
        actionLabel="삭제"
        onAction={async () => {
          if (dialog.kind !== 'delete') return;
          const target = dialog.entry;
          setDialog({kind: 'none'});
          try {
            await files.remove(joinPath(path, target.name));
            toast({body: `‘${target.name}’ ${target.t === 'd' ? '폴더를' : '파일을'} 삭제했어요`});
          } catch (e) {
            toast({body: errorMessage(e), type: 'error'});
          }
          load(path, true);
        }}
      />
    </AppShell>
  );
}

function UploadPanel({uploads, onClear}: {uploads: Upload[]; onClear: () => void}) {
  const active = uploads.filter(u => u.state === 'uploading' || u.state === 'queued').length;
  const failed = uploads.filter(u => u.state === 'failed').length;
  return (
    <Card padding={4}>
      <VStack gap={3}>
        <HStack gap={2} vAlign="center">
          <StackItem size="fill">
            <Heading level={2}>
              {active > 0 ? `${active}개 올리는 중` : failed > 0 ? `${failed}개를 올리지 못했어요` : '모두 올렸어요'}
            </Heading>
          </StackItem>
          {active === 0 && <Button label="닫기" size="sm" variant="ghost" onClick={onClear} />}
        </HStack>
        <VStack gap={3}>
          {uploads.map(u => (
            <VStack key={u.id} gap={1}>
              <HStack gap={2} vAlign="center">
                <StackItem size="fill">
                  <Text maxLines={1}>{u.name}</Text>
                </StackItem>
                <Text type="supporting" hasTabularNumbers>
                  {u.state === 'done'
                    ? '완료'
                    : u.state === 'failed'
                      ? '실패'
                      : u.state === 'queued'
                        ? '대기 중'
                        : `${formatBytes(u.sent)} / ${formatBytes(u.size)}`}
                </Text>
              </HStack>
              <ProgressBar
                label={`${u.name} 올리기`}
                isLabelHidden
                value={u.state === 'done' ? 1 : u.size ? u.sent / u.size : 0}
                max={1}
                variant={u.state === 'failed' ? 'error' : u.state === 'done' ? 'success' : 'accent'}
              />
              {u.error && <Text type="supporting">{u.error}</Text>}
            </VStack>
          ))}
        </VStack>
      </VStack>
    </Card>
  );
}

function NameDialog(props: {
  title: string;
  actionLabel: string;
  initial: string;
  taken: ReadonlySet<string>;
  onClose: () => void;
  onSubmit: (name: string) => Promise<void>;
}) {
  const {title, actionLabel, initial, taken, onClose, onSubmit} = props;
  const [value, setValue] = useState(initial);
  const [attempted, setAttempted] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const problem = nameProblem(value, taken);

  const submit = async () => {
    setAttempted(true);
    if (problem || busy) return;
    setBusy(true);
    try {
      await onSubmit(value.trim().normalize('NFC'));
      onClose();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const message = error ?? (attempted ? problem : null);
  return (
    <Dialog isOpen onOpenChange={open => !open && onClose()} purpose="form" width={420}>
      <DialogHeader title={title} onOpenChange={open => !open && onClose()} />
      <VStack gap={4} padding={4}>
        <TextInput
          label="이름"
          value={value}
          onChange={v => {
            setValue(v);
            setError(null);
          }}
          onEnter={submit}
          hasAutoFocus
          autoCapitalize="off"
          hasAutoCorrect={false}
          enterKeyHint="done"
          status={message ? {type: 'error', message} : undefined}
        />
        <HStack gap={2} hAlign="end">
          <Button label="취소" onClick={onClose} />
          <Button label={actionLabel} variant="primary" isLoading={busy} onClick={submit} />
        </HStack>
      </VStack>
    </Dialog>
  );
}
