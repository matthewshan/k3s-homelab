// Teleport commands for every player. The built-in /tp is for operators only,
// and making everyone an operator would also give them /give, /gamemode and
// the rest.
//
//   /tpto <player>    go to another player, in any dimension
//   /tppos <x y z>    go to coordinates in the current dimension
//
// Full names are homelab:tpto and homelab:tppos. A player can only move
// themselves. Custom commands can only be registered during startup.
import {
  CommandPermissionLevel,
  CustomCommandParamType,
  CustomCommandStatus,
  system,
} from "@minecraft/server";

const fail = (message) => ({ status: CustomCommandStatus.Failure, message });

const callerOf = (origin) =>
  origin.sourceEntity?.typeId === "minecraft:player" ? origin.sourceEntity : undefined;

// Command callbacks run in read-only mode, so the move waits for system.run.
function teleport(player, getTarget, done) {
  system.run(() => {
    try {
      const { location, dimension } = getTarget();
      player.teleport(location, { dimension });
      done();
    } catch (error) {
      console.warn(`[teleport] failed: ${error}`);
      if (player.isValid) player.sendMessage("§cTeleport failed.");
    }
  });
  return { status: CustomCommandStatus.Success };
}

system.beforeEvents.startup.subscribe(({ customCommandRegistry }) => {
  const register = (name, description, parameter, callback) =>
    customCommandRegistry.registerCommand(
      {
        name: `homelab:${name}`,
        description,
        permissionLevel: CommandPermissionLevel.Any,
        cheatsRequired: false,
        mandatoryParameters: [parameter],
      },
      callback,
    );

  register(
    "tpto",
    "Teleport to another player",
    { name: "player", type: CustomCommandParamType.PlayerSelector },
    (origin, targets) => {
      const player = callerOf(origin);
      if (!player) return fail("Only players can use this command.");
      if (targets.length !== 1) return fail("Pick exactly one player who is online.");
      const [target] = targets;
      if (target.id === player.id) return fail("That's you. Pick another player.");
      return teleport(player, () => target, () => {
        player.sendMessage(`Teleported to ${target.name}.`);
        target.sendMessage(`${player.name} teleported to you.`);
      });
    },
  );

  register(
    "tppos",
    "Teleport to coordinates in this dimension",
    { name: "position", type: CustomCommandParamType.Location },
    (origin, location) => {
      const player = callerOf(origin);
      if (!player) return fail("Only players can use this command.");
      return teleport(player, () => ({ location, dimension: player.dimension }), () => {
        player.sendMessage(
          `Teleported to ${[location.x, location.y, location.z].map(Math.floor).join(" ")}.`,
        );
      });
    },
  );
});
