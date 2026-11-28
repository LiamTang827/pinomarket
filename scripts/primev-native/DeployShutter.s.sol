// SPDX-License-Identifier: UNLICENSED
pragma solidity 0.8.26;

import {Script} from "forge-std/Script.sol";
import {console} from "forge-std/console.sol";
import {KeyperSet} from "shutter/KeyperSet.sol";
import {KeyperSetManager} from "shutter/KeyperSetManager.sol";
import {KeyBroadcastContract} from "shutter/KeyBroadcastContract.sol";
import {EonKeyPublish} from "shutter/EonKeyPublish.sol";

contract DeployShutter is Script {
    function run() external {
        address owner = vm.envAddress("DEVNET_ADMIN");
        address[] memory keypers = vm.envAddress("DEVNET_KEYPERS", ",");
        vm.startBroadcast();
        KeyperSetManager manager = new KeyperSetManager(owner);
        manager.initialize(owner, owner);
        KeyBroadcastContract broadcaster = new KeyBroadcastContract(address(manager));
        KeyperSet set = addSet(manager, broadcaster, keypers, 0);
        vm.stopBroadcast();

        console.log("PINOMARKET_KeyperSetManager", address(manager));
        console.log("PINOMARKET_KeyBroadcast", address(broadcaster));
        console.log("PINOMARKET_KeyperSet", address(set));
    }

    function activate() external {
        KeyperSetManager manager = KeyperSetManager(vm.envAddress("DEVNET_KEYPER_SET_MANAGER"));
        KeyBroadcastContract broadcaster = KeyBroadcastContract(vm.envAddress("DEVNET_KEY_BROADCAST"));
        address[] memory keypers = vm.envAddress("DEVNET_KEYPERS", ",");
        vm.startBroadcast();
        // Shuttermint already knows config 0 at genesis. Config 1 is the
        // first newly submitted config and starts the native Shutter DKG.
        addSet(manager, broadcaster, keypers, 1);
        vm.stopBroadcast();
    }

    function addSet(
        KeyperSetManager manager, KeyBroadcastContract broadcaster, address[] memory keypers, uint64 eon
    ) private returns (KeyperSet set) {
        set = new KeyperSet();
        set.addMembers(keypers);
        set.setThreshold(3);
        EonKeyPublish publisher = new EonKeyPublish(address(set), address(broadcaster), eon);
        set.setPublisher(address(publisher));
        set.setFinalized();
        manager.addKeyperSet(uint64(block.number + 20), address(set));
    }
}
