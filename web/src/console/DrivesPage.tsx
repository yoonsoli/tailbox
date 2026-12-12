import {Button} from '@astryxdesign/core/Button';
import {Center} from '@astryxdesign/core/Center';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Heading, Text} from '@astryxdesign/core/Text';
import {Icon} from '@astryxdesign/core/Icon';
import {Layout, LayoutContent, LayoutHeader} from '@astryxdesign/core/Layout';
import {Skeleton} from '@astryxdesign/core/Skeleton';
import {HStack, StackItem, VStack} from '@astryxdesign/core/Stack';
import {Plus} from 'lucide-react';
import {navigate} from '../lib/useHashRoute';
import {DriveCard} from './DriveCard';
import type {Status} from '../api/types';
import {terms} from '../lib/platform';

export function DrivesPage({status, refresh}: {status: Status | null; refresh: () => void}) {
  const drives = status?.drives;
  const isEmpty = drives !== undefined && drives.length === 0;
  const add = () => navigate('add');

  return (
    <Layout
      height="fill"
      contentWidth={880}
      padding={5}
      header={
        <LayoutHeader>
          <HStack gap={3} vAlign="center">
            <StackItem size="fill">
              <VStack gap={0.5}>
                <Heading level={1}>드라이브</Heading>
                <Text type="supporting">서버와 다른 컴퓨터의 폴더가 {terms.fileManager} 안의 평범한 폴더처럼 열려요.</Text>
              </VStack>
            </StackItem>
            {!isEmpty && <Button label="드라이브 추가" variant="primary" icon={<Icon icon={Plus} />} onClick={add} />}
          </HStack>
        </LayoutHeader>
      }
      content={
        <LayoutContent>
          {drives === undefined ? (
            <VStack gap={3}>
              {[0, 1, 2].map(i => (
                <Skeleton key={i} height={116} index={i} />
              ))}
            </VStack>
          ) : isEmpty ? (
            <Center height="100%">
              <EmptyState
                title="첫 드라이브를 연결해 보세요"
                description={`연구실 서버나 내 다른 컴퓨터의 폴더를 이 ${terms.computer}에 그대로 가져와요. 파일은 이 ${terms.computer}에 있어서 바로 열리고, 바뀐 내용은 뒤에서 알아서 맞춰져요.`}
                actions={<Button label="드라이브 추가" variant="primary" size="lg" icon={<Icon icon={Plus} />} onClick={add} />}
              />
            </Center>
          ) : (
            <VStack gap={3}>
              {drives.map(d => (
                <DriveCard key={d.id} drive={d} refresh={refresh} />
              ))}
            </VStack>
          )}
        </LayoutContent>
      }
    />
  );
}
