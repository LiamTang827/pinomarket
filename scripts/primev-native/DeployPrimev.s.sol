// SPDX-License-Identifier: UNLICENSED
pragma solidity 0.8.26;

import {Script} from "forge-std/Script.sol";
import {console} from "forge-std/console.sol";
import {ERC1967Proxy} from "@openzeppelin/contracts/proxy/ERC1967/ERC1967Proxy.sol";
import {BlockTracker} from "primev/BlockTracker.sol";
import {BidderRegistry} from "primev/BidderRegistry.sol";
import {ProviderRegistry} from "primev/ProviderRegistry.sol";
import {PreconfManager} from "primev/PreconfManager.sol";
import {Oracle} from "primev/Oracle.sol";
import {DepositManager} from "primev/DepositManager.sol";

contract DeployPrimev is Script {
    function run() external {
        address owner = vm.envAddress("DEVNET_ADMIN");
        vm.startBroadcast();
        BlockTracker tracker = BlockTracker(payable(address(new ERC1967Proxy(
            address(new BlockTracker()), abi.encodeCall(BlockTracker.initialize, (owner, owner))
        ))));
        BidderRegistry bidder = BidderRegistry(payable(address(new ERC1967Proxy(
            address(new BidderRegistry()),
            abi.encodeCall(BidderRegistry.initialize, (owner, 2e16, owner, address(tracker), 3_600_000, 600_000))
        ))));
        bidder.setDepositManagerImpl(address(new DepositManager(address(bidder), 0.01 ether)));
        ProviderRegistry provider = ProviderRegistry(payable(address(new ERC1967Proxy(
            address(new ProviderRegistry()),
            abi.encodeCall(ProviderRegistry.initialize, (10 ether, owner, 5e16, owner, 86_400_000, 3_600_000))
        ))));
        PreconfManager preconf = PreconfManager(payable(address(new ERC1967Proxy(
            address(new PreconfManager()),
            abi.encodeCall(PreconfManager.initialize, (address(provider), address(bidder), address(0), owner, address(tracker), 500))
        ))));
        Oracle oracle = Oracle(payable(address(new ERC1967Proxy(
            address(new Oracle()),
            abi.encodeCall(Oracle.initialize, (address(preconf), address(tracker), owner, owner))
        ))));
        provider.setPreconfManager(address(preconf));
        bidder.setPreconfManager(address(preconf));
        preconf.updateOracleContract(address(oracle));
        tracker.setProviderRegistry(address(provider));
        vm.stopBroadcast();

        console.log("PINOMARKET_BlockTracker", address(tracker));
        console.log("PINOMARKET_BidderRegistry", address(bidder));
        console.log("PINOMARKET_ProviderRegistry", address(provider));
        console.log("PINOMARKET_PreconfManager", address(preconf));
        console.log("PINOMARKET_Oracle", address(oracle));
    }
}
