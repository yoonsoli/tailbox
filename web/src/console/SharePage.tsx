import {useEffect, useMemo, useState} from 'react';
import {renderSVG} from 'uqr';
import {Banner} from '@astryxdesign/core/Banner';
import {Button} from '@astryxdesign/core/Button';
import {Card} from '@astryxdesign/core/Card';
import {Code} from '@astryxdesign/core/Code';
import {Divider} from '@astryxdesign/core/Divider';
import {FormLayout} from '@astryxdesign/core/FormLayout';
import {Grid} from '@astryxdesign/core/Grid';
import {Icon} from '@astryxdesign/core/Icon';
import {IconButton} from '@astryxdesign/core/IconButton';
import {Layout, LayoutContent, LayoutHeader} from '@astryxdesign/core/Layout';
import {List, ListItem} from '@astryxdesign/core/List';
import {Skeleton} from '@astryxdesign/core/Skeleton';
import {HStack, StackItem, VStack} from '@astryxdesign/core/Stack';
import {Switch} from '@astryxdesign/core/Switch';
import {Heading, Text} from '@astryxdesign/core/Text';
import {TextInput} from '@astryxdesign/core/TextInput';
import {useToast} from '@astryxdesign/core/Toast';
import {FolderOpen, Laptop, Smartphone} from 'lucide-react';
import {engine, errorMessage} from '../api/client';
import type {ShareConfig, ShareUpdate, Status} from '../api/types';
import {terms} from '../lib/platform';

const parseUsers = (raw: string) =>
  raw
    .split(/[\s,]+/)
    .map(s => s.trim())
    .filter(Boolean);

type PublicUpdate = ShareUpdate['public'];

export function SharePage({status, refresh}: {status: Status | null; refresh: () => void}) {
  const toast = useToast();
  const [saved, setSaved] = useState<ShareConfig | null>(null);
  const [folder, setFolder] = useState('');
  const [users, setUsers] = useState('');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    engine
      .getShare()
      .then(c => {
        setSaved(c);
        setFolder(c.folder);
        setUsers(c.allowUsers.join(', '));
      })
      .catch(e => toast({body: errorMessage(e), type: 'error'}));
  }, []);

  const draft: ShareConfig | null = saved && {...saved, folder, allowUsers: parseUsers(users)};
  const isDirty = !!saved && (folder !== saved.folder || parseUsers(users).join() !== saved.allowUsers.join());
  const share = status?.share;
  const url = share?.enabled ? share.url : '';
  const selfName = status?.tailscale.self?.name ?? `이 ${terms.computer}`;
  const keepPublic: PublicUpdate = {enabled: saved?.public.enabled ?? false, password: ''};

  const apply = async (next: ShareConfig, pub: PublicUpdate, message: string) => {
    setBusy(true);
    try {
      setSaved(await engine.setShare({...next, public: pub}));
      toast({body: message});
      return true;
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
      return false;
    } finally {
      setBusy(false);
      refresh();
    }
  };

  const pick = async () => {
    const r = await engine.pickFolder().catch(() => null);
    if (r && 'path' in r) setFolder(r.path);
  };

  return (
    <Layout
      height="fill"
      contentWidth={760}
      padding={5}
      header={
        <LayoutHeader>
          <VStack gap={0.5}>
            <Heading level={1}>이 {terms.computer} 공유하기</Heading>
            <Text type="supporting">
              다른 컴퓨터와 iPhone에서 이 {terms.computer}의 폴더를 열어 보고, 내려받고, 올릴 수 있어요. 기본으로는 내 Tailscale 안에서만 열려요. 비밀번호를 정하면 Tailscale이 없는 기기에서도 내려받을 수 있어요.
            </Text>
          </VStack>
        </LayoutHeader>
      }
      content={
        <LayoutContent>
          {!draft ? (
            <VStack gap={3}>
              <Skeleton height={72} />
              <Skeleton height={160} index={1} />
            </VStack>
          ) : (
            <VStack gap={6}>
              <Card padding={4}>
                <Switch
                  label="공유 켜기"
                  description={
                    draft.enabled ? `${selfName}의 폴더를 공유하고 있어요.` : '켜면 아래 폴더를 Tailscale 주소로 열 수 있어요.'
                  }
                  value={draft.enabled}
                  isLoading={busy}
                  isDisabled={status?.tailscale.running === false}
                  onChange={enabled => apply({...draft, enabled}, keepPublic, enabled ? '공유를 켰어요' : '공유를 껐어요')}
                  labelPosition="start"
                  labelSpacing="spread"
                />
              </Card>

              {status?.tailscale.running === false && (
                <Banner status="warning" title="Tailscale이 꺼져 있어 공유할 수 없어요" description="Tailscale을 켜면 다시 공유할 수 있어요." />
              )}
              {share?.error && <Banner status="error" title="공유를 시작하지 못했어요" description={share.error} />}

              {draft.enabled && (
                <PublicLink
                  config={draft.public}
                  url={share?.publicUrl ?? ''}
                  error={share?.publicError ?? null}
                  busy={busy}
                  onApply={(pub, message) => apply(saved!, pub, message)}
                />
              )}

              {draft.enabled && url && <ShareAddress url={url} selfName={selfName} />}

              <VStack gap={3}>
                <Heading level={2}>설정</Heading>
                <FormLayout>
                  <HStack gap={2} vAlign="end">
                    <StackItem size="fill">
                      <TextInput label="공유할 폴더" value={folder} isReadOnly />
                    </StackItem>
                    <Button label="바꾸기…" icon={<Icon icon={FolderOpen} />} onClick={pick} />
                  </HStack>
                  <TextInput
                    label="들어올 수 있는 사람"
                    value={users}
                    onChange={setUsers}
                    placeholder="me@github"
                    autoCapitalize="off"
                    hasAutoCorrect={false}
                    description="Tailscale 로그인 이름이에요. 쉼표로 여러 명을 적을 수 있고, *를 적으면 내 Tailscale의 모든 사람이 들어와요."
                  />
                </FormLayout>
                {isDirty && (
                  <HStack gap={2} hAlign="end">
                    <Button
                      label="되돌리기"
                      variant="ghost"
                      onClick={() => {
                        setFolder(saved!.folder);
                        setUsers(saved!.allowUsers.join(', '));
                      }}
                    />
                    <Button
                      label={draft.enabled ? '변경 사항 적용' : '저장'}
                      variant="primary"
                      isLoading={busy}
                      onClick={() => apply(draft, keepPublic, draft.enabled ? '변경 사항을 적용했어요' : '저장했어요')}
                    />
                  </HStack>
                )}
              </VStack>
            </VStack>
          )}
        </LayoutContent>
      }
    />
  );
}

function PublicLink(props: {
  config: ShareConfig['public'];
  url: string;
  error: string | null;
  busy: boolean;
  onApply: (pub: PublicUpdate, message: string) => Promise<boolean>;
}) {
  const {config, url, error, busy, onApply} = props;
  // Open when turning the link on with no password yet, or when changing it.
  const [editing, setEditing] = useState(false);
  const [password, setPassword] = useState('');
  const [attempted, setAttempted] = useState(false);
  const tooShort = [...password].length < 8;

  const closeForm = () => {
    setEditing(false);
    setPassword('');
    setAttempted(false);
  };
  const toggle = (on: boolean) => {
    if (on && !config.hasPassword) {
      setEditing(true);
      return;
    }
    closeForm();
    if (on !== config.enabled) void onApply({enabled: on, password: ''}, on ? '공개 링크를 켰어요' : '공개 링크를 껐어요');
  };
  const submit = async () => {
    setAttempted(true);
    if (tooShort || busy) return;
    if (await onApply({enabled: true, password}, config.enabled ? '비밀번호를 바꿨어요' : '공개 링크를 켰어요')) closeForm();
  };

  return (
    <Card padding={4}>
      <VStack gap={4}>
        <Switch
          label="Tailscale 없는 기기에서도 열기"
          description="Funnel로 인터넷에 링크를 열어요. 들어올 때 비밀번호를 물어봐요."
          value={config.enabled || editing}
          isLoading={busy}
          onChange={toggle}
          labelPosition="start"
          labelSpacing="spread"
        />
        <Text type="supporting">
          링크와 비밀번호를 아는 사람은 누구나 이 폴더의 파일을 내려받을 수 있어요. 이 링크로는 파일을 올리거나 지울 수 없어요. 이 {terms.computer}에서 TailBox 앱이 켜져 있을 때만 열려요.
        </Text>
        {config.enabled && error && <Banner status="error" title="공개 링크를 열지 못했어요" description={error} />}
        {editing ? (
          <VStack gap={3}>
            <TextInput
              label={config.hasPassword ? '새 비밀번호' : '비밀번호'}
              type="password"
              value={password}
              onChange={setPassword}
              onEnter={submit}
              hasAutoFocus
              autoComplete="new-password"
              description="8자 이상이에요. 링크를 받을 사람에게는 따로 알려 주세요."
              status={attempted && tooShort ? {type: 'error', message: '8자 이상으로 정해 주세요'} : undefined}
            />
            <HStack gap={2} hAlign="end">
              <Button label="취소" variant="ghost" onClick={closeForm} />
              <Button label={config.enabled ? '비밀번호 바꾸기' : '공개 링크 켜기'} variant="primary" isLoading={busy} onClick={submit} />
            </HStack>
          </VStack>
        ) : (
          config.enabled && (
            <HStack gap={2} vAlign="center">
              <StackItem size="fill">
                <Text type="supporting">비밀번호가 정해져 있어요.</Text>
              </StackItem>
              <Button label="비밀번호 바꾸기" size="sm" onClick={() => setEditing(true)} />
            </HStack>
          )
        )}
        {config.enabled && url && (
          <>
            <Divider />
            <LinkWithQR label="공개 링크 주소" url={url} hint="Tailscale이 없는 컴퓨터나 휴대폰에서 이 주소를 열고 비밀번호를 넣으면 돼요." />
          </>
        )}
      </VStack>
    </Card>
  );
}

function LinkWithQR({label, url, hint}: {label: string; url: string; hint: string}) {
  const toast = useToast();
  // Always dark-on-white: phone cameras read inverted codes poorly.
  const qr = useMemo(
    () => `data:image/svg+xml;utf8,${encodeURIComponent(renderSVG(url, {border: 2, whiteColor: '#ffffff', blackColor: '#000000'}))}`,
    [url],
  );
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(url);
      toast({body: '주소를 복사했어요'});
    } catch {
      toast({body: '복사하지 못했어요. 주소를 길게 눌러 복사해 주세요.', type: 'error'});
    }
  };

  return (
    <HStack gap={5} vAlign="center" wrap="wrap">
      <img src={qr} width={152} height={152} alt={`${url} QR 코드`} />
      <StackItem size="fill">
        <VStack gap={2}>
          <Text type="label">{label}</Text>
          <HStack gap={1} vAlign="center">
            <Code>{url}</Code>
            <IconButton label="주소 복사" tooltip="주소 복사" variant="ghost" size="sm" icon={<Icon icon="copy" />} onClick={copy} />
          </HStack>
          <Text type="supporting">{hint}</Text>
        </VStack>
      </StackItem>
    </HStack>
  );
}

function ShareAddress({url, selfName}: {url: string; selfName: string}) {
  return (
    <Card padding={5}>
      <VStack gap={5}>
        <LinkWithQR label="접속 주소" url={url} hint="iPhone 카메라로 QR 코드를 비추면 바로 열려요. Tailscale 앱이 켜져 있어야 해요." />
        <Divider />
        <Grid columns={{minWidth: 260}} gap={5}>
          <Guide
            icon={Laptop}
            title="다른 컴퓨터에서"
            steps={['TailBox를 열고 ‘드라이브 추가’를 눌러요.', '‘내 다른 컴퓨터’를 고르면 목록에 나타나요.', `‘${selfName}’ 항목을 골라 폴더를 정하면 끝이에요.`]}
          />
          <Guide
            icon={Smartphone}
            title="iPhone에서"
            steps={['Tailscale 앱을 켜고 QR 코드를 카메라로 비춰요.', 'Safari에서 공유 버튼을 누르고 ‘홈 화면에 추가’를 골라요.', '이제 앱처럼 열어서 파일을 보고 올릴 수 있어요.']}
          />
        </Grid>
      </VStack>
    </Card>
  );
}

function Guide({icon, title, steps}: {icon: typeof Laptop; title: string; steps: string[]}) {
  return (
    <VStack gap={2}>
      <HStack gap={2} vAlign="center">
        <Icon icon={icon} color="secondary" />
        <Text type="label">{title}</Text>
      </HStack>
      <List listStyle="decimal" density="compact">
        {steps.map(s => (
          <ListItem key={s} label={<Text>{s}</Text>} />
        ))}
      </List>
    </VStack>
  );
}
