CREATE TABLE `hooks` (
	`agent_id` text NOT NULL,
	`created_at` integer DEFAULT (cast(unixepoch('subsecond') * 1000 as integer)) NOT NULL,
	`id` text PRIMARY KEY NOT NULL,
	`last_used_at` integer,
	`mode` text NOT NULL,
	`organization_id` text NOT NULL,
	`secret` text NOT NULL,
	`stack` text NOT NULL,
	FOREIGN KEY (`agent_id`) REFERENCES `agents`(`id`) ON UPDATE no action ON DELETE cascade,
	FOREIGN KEY (`organization_id`) REFERENCES `organization`(`id`) ON UPDATE no action ON DELETE cascade
);
--> statement-breakpoint
CREATE INDEX `hooks_stack_idx` ON `hooks` (`agent_id`,`stack`);