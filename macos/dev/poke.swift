// Usage: poke close | menu | quit | "item:<status menu item title>" | "js:<script>" | "send:paste:"
import Foundation

DistributedNotificationCenter.default().postNotificationName(
    .init("io.github.yoonsoli.tailbox.debug"), object: CommandLine.arguments[1], userInfo: nil, deliverImmediately: true)
