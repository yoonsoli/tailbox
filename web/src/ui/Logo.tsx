import {iconSrc, useAppearance} from './appearance';

// icon-192.png and icons/<variant>/icon-192.png are generated from brand/ by macos/make-icon.swift (scripts/build.sh).
export function LogoTile({size}: {size: number}) {
  const appearance = useAppearance();
  return <img src={appearance ? iconSrc(appearance.variant) : './icon-192.png'} width={size} height={size} alt="" />;
}
