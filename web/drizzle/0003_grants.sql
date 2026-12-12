CREATE TABLE `member_limits` (
	`email` text NOT NULL,
	`organization_id` text NOT NULL,
	PRIMARY KEY(`organization_id`, `email`),
	FOREIGN KEY (`organization_id`) REFERENCES `organization`(`id`) ON UPDATE no action ON DELETE cascade
);
--> statement-breakpoint
CREATE TABLE `stack_grants` (
	`agent_id` text NOT NULL,
	`email` text NOT NULL,
	`organization_id` text NOT NULL,
	`stack` text NOT NULL,
	PRIMARY KEY(`organization_id`, `email`, `agent_id`, `stack`),
	FOREIGN KEY (`agent_id`) REFERENCES `agents`(`id`) ON UPDATE no action ON DELETE cascade,
	FOREIGN KEY (`organization_id`) REFERENCES `organization`(`id`) ON UPDATE no action ON DELETE cascade
);
