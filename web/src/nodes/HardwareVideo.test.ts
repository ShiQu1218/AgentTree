import { expect, test } from "vitest";
import { validVideoProfile } from "./HardwareVideo";

test("custom stream profiles bound pixel count and FPS",()=>{
  expect(validVideoProfile({width:3840,height:2160,fps:60})).toBe(true);
  expect(validVideoProfile({width:2160,height:3840,fps:60})).toBe(true);
  for(const p of [{width:3840,height:2160,fps:61},{width:7680,height:4320,fps:60},{width:0,height:1080,fps:30},{width:1920.5,height:1080,fps:30}])expect(validVideoProfile(p)).toBe(false);
});
