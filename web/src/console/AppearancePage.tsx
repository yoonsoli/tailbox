import {Banner} from '@astryxdesign/core/Banner';
import {BreadcrumbItem, Breadcrumbs} from '@astryxdesign/core/Breadcrumbs';
import {Layout, LayoutContent, LayoutHeader} from '@astryxdesign/core/Layout';
import {RadioList, RadioListItem} from '@astryxdesign/core/RadioList';
import {HStack, VStack} from '@astryxdesign/core/Stack';
import {Heading, Text} from '@astryxdesign/core/Text';
import {iconSrc, palettes, setAppearance, useAppearance, type MenuBarColor} from '../ui/appearance';

export function AppearancePage() {
  const appearance = useAppearance();

  return (
    <Layout
      contentWidth={880}
      padding={5}
      header={
        <LayoutHeader>
          <VStack gap={0.5}>
            <Breadcrumbs variant="supporting" separator="›" label="위치">
              <BreadcrumbItem>설정</BreadcrumbItem>
              <BreadcrumbItem>모양</BreadcrumbItem>
            </Breadcrumbs>
            <Heading level={1}>모양</Heading>
            <Text type="supporting">Dock과 메뉴 막대, 이 창의 TailBox 아이콘 색을 골라요.</Text>
          </VStack>
        </LayoutHeader>
      }
      content={
        <LayoutContent>
          {appearance ? (
            <VStack gap={6}>
              <RadioList
                label="앱 아이콘"
                value={appearance.variant}
                onChange={variant => setAppearance({...appearance, variant})}>
                {palettes.map(p => (
                  <RadioListItem
                    key={p.id}
                    value={p.id}
                    label={
                      <HStack gap={3} vAlign="center">
                        <img src={iconSrc(p.id)} width={40} height={40} alt="" />
                        {p.label}
                      </HStack>
                    }
                  />
                ))}
              </RadioList>
              <RadioList
                label="메뉴바 아이콘 색"
                value={appearance.menubar}
                onChange={menubar => setAppearance({...appearance, menubar: menubar as MenuBarColor})}>
                <RadioListItem value="system" label="시스템(기본)" description="메뉴 막대 글자색을 따라가요." />
                <RadioListItem
                  value="palette"
                  label="팔레트 색"
                  description="고른 아이콘의 색으로 그려요. 확인이 필요하면 경고색 점이 붙어요."
                />
              </RadioList>
            </VStack>
          ) : (
            <Banner status="info" title="Mac의 TailBox 앱에서 바꿀 수 있어요" />
          )}
        </LayoutContent>
      }
    />
  );
}
