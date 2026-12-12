import {useState} from 'react';
import {Button} from '@astryxdesign/core/Button';
import {Card} from '@astryxdesign/core/Card';
import {Center} from '@astryxdesign/core/Center';
import {VStack} from '@astryxdesign/core/Stack';
import {Heading, Text} from '@astryxdesign/core/Text';
import {TextInput} from '@astryxdesign/core/TextInput';
import {errorMessage, login} from '../api/client';
import {LogoTile} from '../ui/Logo';

export default function LoginScreen({name, onLoggedIn}: {name: string; onLoggedIn: () => void}) {
  const [password, setPassword] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    if (!password || busy) return;
    setBusy(true);
    try {
      await login(password);
      onLoggedIn();
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };

  return (
    <Center height="100dvh" padding={6}>
      <VStack gap={4} hAlign="center" width="100%" maxWidth={400}>
        <VStack gap={2} hAlign="center">
          <LogoTile size={48} />
          <Text type="body" weight="bold" size="lg">
            TailBox
          </Text>
        </VStack>
        <Card padding={8} width="100%">
          <VStack gap={4} hAlign="stretch">
            <VStack gap={1} hAlign="center">
              <Heading level={2}>{name}</Heading>
              <Text type="supporting">비밀번호를 넣으면 이 컴퓨터의 파일을 내려받을 수 있어요.</Text>
            </VStack>
            <TextInput
              label="비밀번호"
              type="password"
              value={password}
              onChange={v => {
                setPassword(v);
                setError(null);
              }}
              onEnter={submit}
              hasAutoFocus
              autoComplete="current-password"
              enterKeyHint="go"
              size="lg"
              status={error ? {type: 'error', message: error} : undefined}
            />
            <Button label="열기" variant="primary" size="lg" isLoading={busy} isDisabled={!password} onClick={submit} />
          </VStack>
        </Card>
      </VStack>
    </Center>
  );
}
