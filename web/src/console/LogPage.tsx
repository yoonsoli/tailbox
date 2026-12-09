import {useEffect, useLayoutEffect, useRef, useState} from 'react';
import {Banner} from '@astryxdesign/core/Banner';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Icon} from '@astryxdesign/core/Icon';
import {Layout, LayoutContent, LayoutHeader} from '@astryxdesign/core/Layout';
import {List, ListItem} from '@astryxdesign/core/List';
import {Skeleton} from '@astryxdesign/core/Skeleton';
import {VStack} from '@astryxdesign/core/Stack';
import {Heading, Text} from '@astryxdesign/core/Text';
import {Timestamp} from '@astryxdesign/core/Timestamp';
import {ScrollText} from 'lucide-react';
import {engine, errorMessage} from '../api/client';
import type {Drive, LogLine} from '../api/types';

const KEEP = 1000;
const LEVEL_ICON = {info: 'info', warn: 'warning', error: 'error'} as const;
const LEVEL_COLOR = {info: 'secondary', warn: 'warning', error: 'error'} as const;

export function LogPage({drives}: {drives: Drive[]}) {
  const [lines, setLines] = useState<LogLine[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const after = useRef(0);
  const endRef = useRef<HTMLDivElement>(null);
  const atBottom = useRef(true);

  useEffect(() => {
    let live = true;
    let timer = 0;
    const poll = () =>
      engine
        .log(after.current)
        .then(r => {
          if (!live) return;
          setError(null);
          if (r.lines.length) after.current = r.lines[r.lines.length - 1].n;
          setLines(prev => [...(prev ?? []), ...r.lines].slice(-KEEP));
        })
        .catch(e => live && setError(errorMessage(e)))
        .finally(() => {
          if (live) timer = window.setTimeout(poll, 1000);
        });
    poll();
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, []);

  const loaded = lines !== null;
  useEffect(() => {
    const el = endRef.current;
    if (!el) return;
    const io = new IntersectionObserver(([e]) => (atBottom.current = e.isIntersecting));
    io.observe(el);
    return () => io.disconnect();
  }, [loaded]);
  useLayoutEffect(() => {
    if (atBottom.current) endRef.current?.scrollIntoView({block: 'end'});
  }, [lines]);

  const driveName = (id: string) => drives.find(d => d.id === id)?.name ?? (id || 'TailBox');

  return (
    <Layout
      height="fill"
      contentWidth={880}
      padding={5}
      header={
        <LayoutHeader>
          <VStack gap={0.5}>
            <Heading level={1}>활동 기록</Heading>
            <Text type="supporting">TailBox가 주고받은 파일과 생긴 일을 시간 순서대로 보여 줘요.</Text>
          </VStack>
        </LayoutHeader>
      }
      content={
        <LayoutContent>
          <VStack gap={3}>
            {error && <Banner status="error" title="기록을 불러오지 못했어요" description={error} />}
            {lines === null ? (
              <VStack gap={2}>
                {[0, 1, 2, 3].map(i => (
                  <Skeleton key={i} height={44} index={i} />
                ))}
              </VStack>
            ) : lines.length === 0 ? (
              <EmptyState
                icon={<Icon icon={ScrollText} size="lg" color="secondary" />}
                title="아직 기록이 없어요"
                description="드라이브를 연결하면 주고받은 파일이 여기에 차례로 쌓여요."
              />
            ) : (
              <List density="compact" hasDividers>
                {lines.map(l => (
                  <ListItem
                    key={l.n}
                    align="first-line"
                    startContent={<Icon icon={LEVEL_ICON[l.level]} size="sm" color={LEVEL_COLOR[l.level]} />}
                    label={<Text>{l.msg}</Text>}
                    description={
                      <Text type="supporting">
                        <Timestamp value={l.ts} format="time" /> · {driveName(l.drive)}
                      </Text>
                    }
                  />
                ))}
              </List>
            )}
            <VStack ref={endRef} />
          </VStack>
        </LayoutContent>
      }
    />
  );
}
