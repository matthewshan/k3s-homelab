// The server keeps the world clock running with nobody online, so players
// would often join in the middle of the night. This stops day/night and
// weather while the server is empty and starts them again when someone joins.
//
// Both gamerules are saved in the world. If this pack is ever removed, run
// "gamerule dodaylightcycle true" and "gamerule doweathercycle true" once.
import { system, world } from "@minecraft/server";
// The pack has one entry script, so the teleport commands load from here.
import "./player-teleport.js";

system.runInterval(() => {
  const active = world.getAllPlayers().length > 0;
  if (world.gameRules.doDayLightCycle === active) return;
  world.gameRules.doDayLightCycle = active;
  world.gameRules.doWeatherCycle = active;
  console.warn(active ? "[pause] player online, clock running" : "[pause] server empty, clock stopped");
}, 20);
